package cli

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/server"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/spf13/cobra"
)

func newStartCommand(options *commandOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "start",
		Short: "Start the M-Factory control plane",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			mFactoryConfig, err := config.LoadConfig(options.configPath)
			if err != nil {
				return err
			}
			loaded, err := factory.Load(mFactoryConfig.Server.Factory)
			if err != nil {
				return fmt.Errorf("load factory: %w", err)
			}
			if svc := strings.TrimSpace(os.Getenv("K_SERVICE")); svc != "" && !config.IsPostgresURL(mFactoryConfig.Server.Database) {
				return fmt.Errorf("refusing to start on Cloud Run (K_SERVICE=%q) with SQLite database; set %s to a PostgreSQL connection URL", svc, config.DatabaseURLEnv)
			}
			store, err := tickets.Open(mFactoryConfig.Server.Database)
			if err != nil {
				return err
			}
			defer store.Close()
			log := newTimestampWriter(options.stderr, time.Now)
			server, err := server.New(mFactoryConfig, store, loaded, options.version, log)
			if err != nil {
				return err
			}
			warnNoOperatorToken := !mFactoryConfig.Auth.Gitea.Enabled && !hasActiveOperatorToken(command.Context(), store)
			var tokenWarnings []string
			for _, section := range mFactoryConfig.Forges() {
				if section.CheckCredentials() != nil {
					tokenWarnings = append(tokenWarnings, section.ForgeKind().TokenEnv()+" is not set; export it as the token of the account that merges into protected branches, or the control plane cannot watch or merge pull requests on "+section.ForgeKind().Name())
				}
			}
			var cleanupState func()
			defer func() {
				if cleanupState != nil {
					cleanupState()
				}
			}()
			return server.Serve(command.Context(), func(address net.Addr) {
				cleanupState = writeControlPlaneState(mFactoryConfig, address)
				listenURL := controlPlaneURL(address.String(), mFactoryConfig.Server.TLSCert != "")
				fmt.Fprintf(log, "m-factory: control plane listening on %s\n", listenURL)
				if warnNoOperatorToken {
					fmt.Fprintln(log, "m-factory: hint: no operator tokens exist yet; create one to sign in with: m-factory token create <name>")
				}
				for _, warning := range tokenWarnings {
					fmt.Fprintln(log, "m-factory: warning: "+warning)
				}
			})
		},
	}
}

func hasActiveOperatorToken(ctx context.Context, store *tickets.Store) bool {
	tokens, err := store.ListTokens(ctx)
	if err != nil {
		return true
	}
	for _, token := range tokens {
		if token.RevokedAt == nil && tickets.Allows(token.Role, tickets.RoleOperator) {
			return true
		}
	}
	return false
}
