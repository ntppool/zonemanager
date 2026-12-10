package cmd

import (
	"context"
	"fmt"
	"log/slog"

	"go.ntppool.org/zonemanager/geodns"
)

// BuildCmd writes the GeoDNS zone file.
type BuildCmd struct {
	Shared `embed:""`

	Origin string   `name:"origin" required:"" help:"Zone origin, for example pool.ntp.dev"`
	OutDir string   `name:"out-dir" required:"" type:"path" help:"Directory for <origin>.json"`
	NS     []string `name:"ns" required:"" help:"Name server for the zone, with trailing dot (repeatable)"`
	Static string   `name:"static" type:"path" help:"JSON file with extra records: label, record type, records"`
}

func (c *BuildCmd) Run(ctx context.Context) error {
	// Check the origin and read the static records first so a bad value
	// fails before the database is touched.
	if err := geodns.CheckOrigin(c.Origin); err != nil {
		return err
	}
	static, err := loadStatic(c.Static)
	if err != nil {
		return err
	}

	rep, in, err := run(ctx, &c.Shared, true)
	if err != nil {
		return err
	}

	cfg := c.Config()
	data, err := geodns.Build(rep.Results, geodns.Options{
		Origin:       c.Origin,
		Serial:       rep.Time.Unix(),
		TTL:          in.TTL,
		NS:           c.NS,
		Static:       static,
		ServerLimit:  cfg.ServerLimit,
		AccountLimit: cfg.AccountLimit,
	})
	if err != nil {
		return fmt.Errorf("building zone file: %w", err)
	}

	path, err := geodns.WriteFile(c.OutDir, c.Origin, data)
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "wrote zone file", "path", path, "serial", rep.Time.Unix(), "bytes", len(data))
	return nil
}
