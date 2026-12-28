package cli

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/shared/program"
	"github.com/spf13/cobra"
)

const healthcheckTimeout = 5 * time.Second

// newHealthcheckCommand asks a control plane on this machine whether it is
// ready, for a container's HEALTHCHECK in images without curl. It exits 0
// when GET /readyz answers 200 and 1 otherwise, as Docker expects.
func newHealthcheckCommand(options *commandOptions) *cobra.Command {
	var serverURL string
	command := &cobra.Command{
		Use:   "healthcheck",
		Short: "Check that the control plane on this machine is ready (for container health checks)",
		Long: "Ask the control plane's GET /readyz whether it is up and its database answers. It finds the control plane " +
			"from server.listen in config.yaml (or --config), else from the address a running control plane recorded next to it. " +
			"Exits 0 when ready and 1 when not, with the reason on stderr.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := runHealthcheck(cmd.Context(), options, serverURL); err != nil {
				return &program.RuntimeError{Cause: err}
			}
			return nil
		},
	}
	command.Flags().StringVar(&serverURL, "url", "", "control plane URL (default $M_FACTORY_URL or from config.yaml)")
	return command
}

func runHealthcheck(ctx context.Context, options *commandOptions, flagURL string) error {
	target := strings.TrimSpace(flagURL)
	if target == "" {
		target = strings.TrimSpace(os.Getenv("M_FACTORY_URL"))
	}
	if target == "" {
		// server.listen first: a wildcard listener maps to 127.0.0.1, which
		// every container has, where the recorded bound address may be [::1].
		cfg, err := config.LoadConfig(options.configPath)
		if err == nil {
			target = controlPlaneURL(cfg.Server.Listen, cfg.Server.TLSCert != "")
		} else if state, ok := findControlPlaneState(options.configPath); ok {
			target = state.URL
		} else {
			return fmt.Errorf("find the control plane: %w; run this next to config.yaml, or pass --config or --url", err)
		}
	}
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("invalid control plane URL %q", target)
	}
	ctx, cancel := context.WithTimeout(ctx, healthcheckTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(target, "/")+"/readyz", nil)
	if err != nil {
		return err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if isLoopback(parsed.Hostname()) {
		// The certificate names the public host, not 127.0.0.1. The probe
		// sends no credentials and only reads whether the local process is
		// ready, so it does not verify it.
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	response, err := (&http.Client{Transport: transport}).Do(request)
	if err != nil {
		return fmt.Errorf("the control plane at %s does not answer: %w", target, err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if response.StatusCode == http.StatusOK {
		fmt.Fprintln(options.stdout, "ready")
		return nil
	}
	var answer struct {
		Error string `json:"error"`
		Fix   string `json:"fix"`
	}
	if json.Unmarshal(body, &answer) == nil && answer.Error != "" {
		if answer.Fix != "" {
			return fmt.Errorf("not ready: %s; %s", answer.Error, answer.Fix)
		}
		return errors.New("not ready: " + answer.Error)
	}
	return fmt.Errorf("not ready: GET %s/readyz answered HTTP %d", strings.TrimRight(target, "/"), response.StatusCode)
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
