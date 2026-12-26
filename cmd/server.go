package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"go.ntppool.org/common/auth/downloadtoken"
	"go.ntppool.org/common/config/depenv"
	"go.ntppool.org/common/database/pgdb"
	"go.ntppool.org/common/health"
	"go.ntppool.org/common/metricsserver"
	"golang.org/x/sync/errgroup"

	"go.ntppool.org/zonemanager/demand"
	"go.ntppool.org/zonemanager/ntpdb"
)

// ServerCmd builds the zone on a schedule and serves downloads, metrics,
// and health checks.
type ServerCmd struct {
	Shared    `embed:""`
	ZoneFlags `embed:""`

	Interval       time.Duration `name:"interval" default:"3m" help:"Time between zone builds (a build also runs at each slot boundary)"`
	DemandInterval time.Duration `name:"demand-interval" default:"1h" help:"Time between demand data fetches"`
	MetricsPort    int           `name:"metrics-port" default:"9000" help:"Port for Prometheus metrics"`
	HTTPPort       int           `name:"http-port" default:"8000" help:"Port for the zone download endpoint"`
	HealthPort     int           `name:"health-port" default:"8080" help:"Port for health checks"`

	DeploymentMode   string `name:"deployment-mode" env:"DEPLOYMENT_MODE" required:"" help:"Deployment environment: devel, test or prod. Download tokens must be issued by its API (API_HOST overrides the API's URL)"`
	DownloadKeysFile string `name:"download-keys-file" env:"DOWNLOAD_KEYS_FILE" help:"PEM file with the public keys trusted for download tokens. Without keys, every download is refused"`
}

// Validate is called by Kong after parsing.
func (c *ServerCmd) Validate() error {
	if !c.Time.IsZero() {
		return errors.New("--time can't be used with server")
	}
	// The zone serial is the build time in seconds; builds closer
	// together could write different zones with the same serial.
	if c.Interval < time.Second {
		return errors.New("--interval must be at least 1s")
	}
	if c.DemandInterval <= 0 {
		return errors.New("--demand-interval must be positive")
	}
	_, err := c.deployment()
	return err
}

// deployment returns the environment --deployment-mode names. An empty
// value, which Kong accepts for a required flag, is an error too.
func (c *ServerCmd) deployment() (depenv.DeploymentEnvironment, error) {
	d := depenv.DeploymentEnvironmentFromString(c.DeploymentMode)
	if d == depenv.DeployUndefined {
		return d, fmt.Errorf("--deployment-mode must be devel, test or prod, not %q", c.DeploymentMode)
	}
	return d, nil
}

// downloadVerifier returns the verifier for tokens that the environment's
// API issues for zone downloads.
func (c *ServerCmd) downloadVerifier(ctx context.Context) (*downloadtoken.Verifier, error) {
	d, err := c.deployment()
	if err != nil {
		return nil, err
	}
	issuer := d.APIHost()
	return downloadtoken.New(ctx, downloadtoken.Config{
		Issuer:   issuer,
		Audience: issuer + downloadPrefix,
		KeysFile: c.DownloadKeysFile,
	})
}

func (c *ServerCmd) Run(ctx context.Context) error {
	// Check the settings and read the static records before starting;
	// these don't change while the server runs.
	cfg, err := c.validConfig()
	if err != nil {
		return err
	}
	static, err := c.prepare()
	if err != nil {
		return err
	}

	verifier, err := c.downloadVerifier(ctx)
	if err != nil {
		return err
	}

	pool, err := pgdb.OpenPool(ctx, pgdb.DefaultPoolOptions())
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer pool.Close()
	q := ntpdb.New(pool)

	cache := &demandCache{
		load: func(ctx context.Context) (demand.Shares, demand.Source, error) {
			return demand.Load(ctx, http.DefaultClient, c.DemandURL, c.DemandSnapshot, true)
		},
		interval: c.DemandInterval,
	}

	build := func(ctx context.Context, t time.Time) (buildResult, error) {
		shares, source, err := cache.get(ctx, t)
		if err != nil {
			return buildResult{}, err
		}
		rep, in, err := allocate(ctx, q, shares, source, t, cfg, c.SharedZoneDemand)
		if err != nil {
			return buildResult{}, err
		}
		return c.write(ctx, rep, in, cfg, static)
	}

	m := metricsserver.New()
	d := newDaemon(build, newMetrics(m.Registry()))
	ek, err := newDownloadServer(c.HTTPPort, m.Registry(), c.Origin, d.current, verifier)
	if err != nil {
		return err
	}
	hs := health.NewServer(nil,
		health.WithReadinessHandler(d.ready),
		health.WithStartupHandler(d.ready),
		health.WithServiceName("zonemanager"),
	)

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return m.ListenAndServe(ctx, c.MetricsPort) })
	g.Go(func() error { return hs.Listen(ctx, c.HealthPort) })
	g.Go(func() error { return ek.Start(ctx) })
	g.Go(func() error { return verifier.Watch(ctx) })
	g.Go(func() error { return d.run(ctx, c.Interval, cfg.SlotLength) })
	return g.Wait()
}

// demandCache keeps the demand data between builds. It loads again when
// it has no data, when the data came from the snapshot (so a failed fetch
// is retried on the next build) or when the data is older than interval.
// It isn't safe for concurrent use; the daemon runs one build at a time.
type demandCache struct {
	load     func(ctx context.Context) (demand.Shares, demand.Source, error)
	interval time.Duration

	shares   demand.Shares
	source   demand.Source
	loadedAt time.Time
}

func (c *demandCache) get(ctx context.Context, now time.Time) (demand.Shares, demand.Source, error) {
	if !c.loadedAt.IsZero() && c.source.Origin != demand.OriginSnapshot && now.Sub(c.loadedAt) < c.interval {
		return c.shares, c.source, nil
	}
	shares, source, err := c.load(ctx)
	if err != nil {
		return demand.Shares{}, demand.Source{}, err
	}
	c.shares, c.source, c.loadedAt = shares, source, now
	return shares, source, nil
}
