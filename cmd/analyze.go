package cmd

import (
	"context"

	"golang.org/x/exp/slog"
)

// AnalyzeCmd analyzes traffic and zones.
type AnalyzeCmd struct{}

func (c *AnalyzeCmd) Run(ctx context.Context) error {
	slog.InfoContext(ctx, "analyze")
	return nil
}
