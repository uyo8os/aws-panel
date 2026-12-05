package cmd

import (
	"os"

	"github.com/spf13/cobra"
	"github.com/uyo8os/aws-panel/internal/app"
	"github.com/uyo8os/aws-panel/internal/config"
	"github.com/uyo8os/aws-panel/pkg/logger"
)

func runCommand(path *string) *cobra.Command {
	return &cobra.Command{
		Use: "run", Short: "Run HTTP, task worker and scheduler in one process",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			cfg, err := config.Load(*path)
			if err != nil {
				return err
			}
			return app.Run(command.Context(), cfg, logger.New(os.Stdout, cfg.Log.Level))
		},
	}
}
