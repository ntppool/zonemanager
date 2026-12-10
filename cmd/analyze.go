package cmd

import (
	"context"
	"os"

	"go.ntppool.org/zonemanager/report"
)

// AnalyzeCmd reports the allocation without writing a zone file.
type AnalyzeCmd struct {
	Shared `embed:""`

	JSON bool `name:"json" help:"Write the full report as JSON, including every zone's members"`
}

func (c *AnalyzeCmd) Run(ctx context.Context) error {
	rep, _, err := run(ctx, &c.Shared, false)
	if err != nil {
		return err
	}
	if c.JSON {
		return report.JSON(os.Stdout, rep)
	}
	return report.Text(os.Stdout, rep)
}
