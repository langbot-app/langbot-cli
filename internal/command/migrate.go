package command

import (
	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
	"github.com/spf13/cobra"
)

func newMigrateCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var from, to string
	var yes, dry bool
	cmd := &cobra.Command{Use: "migrate", Short: i18n.T("Migrate data to an installed native instance"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			if !yes && !dry {
				return app.Result{Data: map[string]any{"failed_step": "migrate_preflight", "rolled_back": false}}, result.New("precondition", i18n.T("Migration stops both instances; explicitly pass --yes"))
			}
			return service.Migrate(cmd.Context(), from, to, dry)
		})
	}}
	cmd.Flags().StringVar(&from, "from", "", "Source instance name or directory")
	cmd.Flags().StringVar(&to, "to", "", "Target native instance name or directory")
	cmd.Flags().BoolVar(&dry, "dry-run", false, "Check prerequisites without modifying instances")
	cmd.Flags().BoolVar(&yes, "yes", false, "Confirm migration")
	return cmd
}
