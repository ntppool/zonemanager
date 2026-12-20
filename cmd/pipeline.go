package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"go.ntppool.org/common/database/pgdb"

	"go.ntppool.org/zonemanager/dbinput"
	"go.ntppool.org/zonemanager/demand"
	"go.ntppool.org/zonemanager/ntpdb"
	"go.ntppool.org/zonemanager/report"
	"go.ntppool.org/zonemanager/smallzones"
	"go.ntppool.org/zonemanager/zones"
)

// Shared holds the flags that analyze and build have in common.
type Shared struct {
	DemandURL      string    `name:"demand-url" env:"DEMAND_URL" default:"https://www.ntppool.org/api/data/usercc" help:"Where to fetch each country's share of DNS queries"`
	DemandSnapshot string    `name:"demand-snapshot" env:"DEMAND_SNAPSHOT" required:"" type:"path" help:"Last-good demand snapshot, used when the fetch fails (build and server write it, analyze only reads it)"`
	Time           time.Time `name:"time" help:"Time to build for, RFC 3339, for example 2026-12-09T10:00:00Z (default: now)"`

	Coverage         float64       `name:"coverage" default:"0.9" help:"Share of a zone's demand its servers should cover"`
	Keep             float64       `name:"keep" default:"1.0" help:"Share of a zone's target its own servers fill before overflow is added"`
	MinServers       int           `name:"min-servers" default:"20" help:"Minimum servers per zone (floor)"`
	MinServersFactor float64       `name:"min-servers-factor" default:"0.3" help:"Minimum servers per zone, scaled by the zone's demand"`
	ServerLimit      float64       `name:"server-limit" default:"0.15" help:"Largest share of a zone one server may supply"`
	AccountLimit     float64       `name:"account-limit" default:"0.20" help:"Largest share of a zone one account may supply"`
	Slot             time.Duration `name:"slot" default:"15m" help:"Length of a time slot"`

	SharedZoneDemand float64 `name:"shared-zone-demand" env:"SHARED_ZONE_DEMAND" default:"0.0005" help:"Countries with no servers and demand below this share, in both IP versions, share one zone per continent (0 turns it off)"`
}

// Config returns the allocation settings from the flags.
func (s *Shared) Config() zones.Config {
	return zones.Config{
		Coverage:         s.Coverage,
		Keep:             s.Keep,
		MinServersFloor:  s.MinServers,
		MinServersFactor: s.MinServersFactor,
		ServerLimit:      s.ServerLimit,
		AccountLimit:     s.AccountLimit,
		SlotLength:       s.Slot,
	}
}

// validConfig returns the allocation settings from the flags, checked.
// Commands check them before reading any input; this also keeps a zero
// slot length away from zones.Slot.
func (s *Shared) validConfig() (zones.Config, error) {
	cfg := s.Config()
	if err := cfg.Validate(); err != nil {
		return zones.Config{}, fmt.Errorf("invalid settings: %w", err)
	}
	if !(s.SharedZoneDemand >= 0 && s.SharedZoneDemand < 1) {
		return zones.Config{}, fmt.Errorf("invalid settings: --shared-zone-demand %v must be at least 0 and below 1", s.SharedZoneDemand)
	}
	return cfg, nil
}

// loadStatic reads the --static file: label, then record type, then the
// records, as GeoDNS expects them. An empty path means no static records.
func loadStatic(path string) (map[string]map[string]json.RawMessage, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("static records: %w", err)
	}
	defer f.Close()

	dec := json.NewDecoder(f)
	var static map[string]map[string]json.RawMessage
	if err := dec.Decode(&static); err != nil {
		return nil, fmt.Errorf("static records %s: %w", path, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("static records %s: unexpected data after the JSON object", path)
	}
	return static, nil
}

// run reads the inputs and allocates the servers for both IP versions.
// With save true a good demand response is written to the snapshot file.
func run(ctx context.Context, o *Shared, save bool) (report.Report, dbinput.Inputs, error) {
	t := o.Time
	if t.IsZero() {
		t = time.Now()
	}

	cfg, err := o.validConfig()
	if err != nil {
		return report.Report{}, dbinput.Inputs{}, err
	}

	pool, err := pgdb.OpenPool(ctx, pgdb.DefaultPoolOptions())
	if err != nil {
		return report.Report{}, dbinput.Inputs{}, fmt.Errorf("opening database: %w", err)
	}
	defer pool.Close()

	shares, source, err := demand.Load(ctx, http.DefaultClient, o.DemandURL, o.DemandSnapshot, save)
	if err != nil {
		return report.Report{}, dbinput.Inputs{}, err
	}

	return allocate(ctx, ntpdb.New(pool), shares, source, t, cfg, o.SharedZoneDemand)
}

// allocate reads the servers and zones as of t and allocates them for
// both IP versions with the given demand. cfg must be valid, and
// sharedDemand is the --shared-zone-demand threshold. The report time is
// t in UTC.
func allocate(ctx context.Context, q *ntpdb.Queries, shares demand.Shares, source demand.Source,
	t time.Time, cfg zones.Config, sharedDemand float64,
) (report.Report, dbinput.Inputs, error) {
	t = t.UTC()
	slot := zones.Slot(t, cfg.SlotLength)

	in, err := dbinput.Load(ctx, q, t)
	if err != nil {
		return report.Report{}, dbinput.Inputs{}, err
	}

	results, shared, unmatched, err := allocateVersions(in, shares, cfg, slot, sharedDemand)
	if err != nil {
		return report.Report{}, dbinput.Inputs{}, err
	}

	rep := report.Report{
		Time:        t,
		Slot:        slot,
		Demand:      source,
		DemandStart: shares.Start,
		DemandEnd:   shares.End,
		Results:     results,
		Unmatched:   unmatched,
		Unknown: map[zones.IPVersion]float64{
			zones.V4: shares.UnknownV4,
			zones.V6: shares.UnknownV6,
		},
		SharedDemand: sharedDemand,
		Shared:       shared,
	}

	demandAge := "unknown"
	if age, ok := shares.Age(t); ok {
		demandAge = age.Round(time.Minute).String()
	}
	slog.InfoContext(ctx, "allocated", "time", t.Format(time.RFC3339), "slot", slot,
		"demand_source", source.Origin, "demand_age", demandAge, "shared_zones", len(shared))
	return rep, in, nil
}

// allocateVersions is the part of allocate after the database read. It
// picks the shared zones from both IP versions' countries, then allocates
// each version with the shared zones' members merged into one country
// per zone.
func allocateVersions(in dbinput.Inputs, shares demand.Shares, cfg zones.Config, slot int64,
	sharedDemand float64,
) (results []zones.Result, shared []smallzones.Zone, unmatched map[zones.IPVersion]map[string]float64, err error) {
	byVersion := map[zones.IPVersion]map[string]float64{
		zones.V4: shares.V4,
		zones.V6: shares.V6,
	}
	versions := []zones.IPVersion{zones.V4, zones.V6}

	countries := make(map[zones.IPVersion][]zones.Country, len(versions))
	continents := make(map[zones.IPVersion][]string, len(versions))
	unmatched = make(map[zones.IPVersion]map[string]float64, len(versions))
	for _, v := range versions {
		countries[v], continents[v], unmatched[v] = dbinput.Countries(in.Zones, byVersion[v])
	}

	shared, err = smallzones.Choose(countries, in.Servers, sharedDemand)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("choosing shared zones: %w", err)
	}

	for _, v := range versions {
		merged, err := smallzones.Merge(countries[v], v, shared)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("merging shared zones for %s: %w", v, err)
		}
		res, err := zones.Allocate(zones.Input{
			IPVersion:  v,
			Servers:    in.Servers[v],
			Countries:  merged,
			Continents: continents[v],
		}, cfg, slot)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("allocating %s: %w", v, err)
		}
		results = append(results, res)
	}
	return results, shared, unmatched, nil
}
