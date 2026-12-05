package cmd

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/spf13/cobra"
	"github.com/uyo8os/aws-panel/internal/config"
)

func healthcheckCommand(path *string) *cobra.Command {
	var address string
	command := &cobra.Command{
		Use: "healthcheck", Short: "Check local application readiness", Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			origin := address
			if *path != "" && !command.Flags().Changed("address") {
				cfg, err := config.Load(*path)
				if err != nil {
					return err
				}
				host, port, _ := net.SplitHostPort(cfg.HTTP.Address)
				switch host {
				case "", "0.0.0.0":
					host = "127.0.0.1"
				case "::":
					host = "::1"
				}
				endpoint := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port)}
				origin = endpoint.String()
			}
			client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
			defer client.CloseIdleConnections()
			request, err := http.NewRequestWithContext(command.Context(), http.MethodGet, origin+"/health/ready", nil)
			if err != nil {
				return errors.New("invalid healthcheck address")
			}
			response, err := client.Do(request)
			if err != nil {
				return errors.New("application is unavailable")
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				return errors.New("application is not ready")
			}
			return nil
		},
	}
	command.Flags().StringVar(&address, "address", "http://127.0.0.1:"+config.DefaultHTTPPort, "local HTTP origin")
	return command
}
