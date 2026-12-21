package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"go.ntppool.org/zonemanager/dbinput"
	"go.ntppool.org/zonemanager/geodns"
	"go.ntppool.org/zonemanager/report"
	"go.ntppool.org/zonemanager/smallzones"
	"go.ntppool.org/zonemanager/zones"
)

// ZoneFlags holds the zone file flags that build and server have in common.
type ZoneFlags struct {
	Origin string   `name:"origin" required:"" help:"Zone origin, for example pool.ntp.dev"`
	OutDir string   `name:"out-dir" type:"path" help:"Directory for <origin>.json (optional for server)"`
	NS     []string `name:"ns" required:"" help:"Name server for the zone, with trailing dot (repeatable)"`
	Static string   `name:"static" type:"path" help:"JSON file with extra records: label, record type, records"`
}

// prepare checks the origin and reads the static records. Commands call
// it first so a bad value fails before the database is touched.
func (z *ZoneFlags) prepare() (map[string]map[string]json.RawMessage, error) {
	if err := geodns.CheckOrigin(z.Origin); err != nil {
		return nil, err
	}
	return loadStatic(z.Static)
}

// write builds the zone for rep and writes it when an output directory
// is configured. The serial is the report time.
func (z *ZoneFlags) write(ctx context.Context, rep report.Report, in dbinput.Inputs,
	cfg zones.Config, static map[string]map[string]json.RawMessage,
) (buildResult, error) {
	serial := rep.Time.Unix()
	aliases, skipped := sharedAliases(rep)
	for _, name := range skipped {
		slog.WarnContext(ctx, "shared zone left without servers; its countries fall back to the continent", "zone", name)
	}
	data, err := geodns.Build(rep.Results, geodns.Options{
		Origin:       z.Origin,
		Serial:       serial,
		TTL:          in.TTL,
		NS:           z.NS,
		Static:       static,
		ServerLimit:  cfg.ServerLimit,
		AccountLimit: cfg.AccountLimit,
		Shared:       aliases,
	})
	if err != nil {
		return buildResult{}, fmt.Errorf("building zone file: %w", err)
	}

	if z.OutDir != "" {
		path, err := geodns.WriteFile(z.OutDir, z.Origin, data)
		if err != nil {
			return buildResult{}, err
		}
		slog.InfoContext(ctx, "wrote zone file", "path", path, "serial", serial, "bytes", len(data))
	} else {
		slog.InfoContext(ctx, "built zone", "serial", serial, "bytes", len(data))
	}
	return buildResult{Report: rep, Serial: serial, Data: data}, nil
}

// sharedAliases returns geodns.Options.Shared for rep: each member of a
// shared zone that has members in every version whose result has servers,
// when at least one version has servers. skipped names the zones left
// out. Their countries get no alias and fall back to the continent label,
// as a country zone without members does.
func sharedAliases(rep report.Report) (aliases map[string]string, skipped []string) {
	var kept []smallzones.Zone
	for _, z := range rep.Shared {
		filled, served := true, false
		for _, r := range rep.Results {
			if r.Servers == 0 {
				continue
			}
			served = true
			if zr, ok := r.Zone(z.Name); !ok || len(zr.Members) == 0 {
				filled = false
				break
			}
		}
		if filled && served {
			kept = append(kept, z)
		} else {
			skipped = append(skipped, z.Name)
		}
	}
	return smallzones.Aliases(kept), skipped
}

// BuildCmd writes the GeoDNS zone file.
type BuildCmd struct {
	Shared    `embed:""`
	ZoneFlags `embed:""`
}

// Validate is called by Kong after parsing.
func (c *BuildCmd) Validate() error {
	if c.OutDir == "" {
		return errors.New("--out-dir is required for build")
	}
	return nil
}

func (c *BuildCmd) Run(ctx context.Context) error {
	cfg, err := c.validConfig()
	if err != nil {
		return err
	}
	static, err := c.prepare()
	if err != nil {
		return err
	}

	rep, in, err := run(ctx, &c.Shared, true)
	if err != nil {
		return err
	}

	_, err = c.write(ctx, rep, in, cfg, static)
	return err
}
