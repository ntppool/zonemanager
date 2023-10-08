package cmd

import (
	"github.com/spf13/cobra"
	"golang.org/x/exp/slog"
)

func analyzeCmd() *cobra.Command {

	return &cobra.Command{
		Use:   "analyze",
		Short: "Analyze traffic and zones",
		Long:  ``,
		Run: func(cmd *cobra.Command, args []string) {

			slog.Info("analyze")

		},
	}

}
