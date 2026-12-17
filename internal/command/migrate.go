package command

import (
	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
	"github.com/spf13/cobra"
)

const migrateLocalTargets = "Migration runs on this computer. Select local instances with --from and --to and omit remote connection and identity flags."

func newMigrateCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var from, to string
	var yes, dry bool
	cmd := &cobra.Command{Use: "migrate", Short: i18n.T("Migrate data to an installed native instance"), Long: i18n.T(migrateLocalTargets), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			if flags.contextSet || flags.endpointSet || flags.apiKeyStdin || flags.asMember {
				return app.Result{Data: map[string]any{"failed_step": "migrate_preflight", "rolled_back": false}}, result.New("input", i18n.T(migrateLocalTargets))
			}
			if !yes && !dry {
				return app.Result{Data: map[string]any{"failed_step": "migrate_preflight", "rolled_back": false}}, result.New("precondition", i18n.T("Migration stops both instances; explicitly pass --yes"))
			}
			return service.Migrate(cmd.Context(), from, to, dry, flags.timeout, flags.timeoutSet)
		})
	}}
	cmd.Flags().StringVar(&from, "from", "", i18n.T("Local source instance name or directory"))
	cmd.Flags().StringVar(&to, "to", "", i18n.T("Local target native instance name or directory"))
	cmd.Flags().BoolVar(&dry, "dry-run", false, i18n.T("Check prerequisites without modifying instances"))
	cmd.Flags().BoolVar(&yes, "yes", false, i18n.T("Confirm migration"))
	return cmd
}
