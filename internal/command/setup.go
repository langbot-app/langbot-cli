package command

import (
	"fmt"

	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/deploy"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
	"github.com/spf13/cobra"
)

func newSetupCommand(deps Dependencies, flags *globalFlags) *cobra.Command {
	var setup deploy.SetupOptions
	var profile string
	cmd := &cobra.Command{Use: "setup", Short: i18n.T("Connect this machine to Core in the browser"), Args: cobra.NoArgs,
		Example: "lbctl setup --endpoint https://core.example\nlbctl setup --endpoint https://core.example --no-browser --foreground",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !flags.endpointSet || flags.apiKeyStdin || flags.configSet || flags.contextSet || flags.asMember || flags.timeoutSet || flags.verbose {
				return result.New("input", "Use lbctl setup --endpoint with no management credentials")
			}
			setup.Prompt = func(link, code string) {
				fmt.Fprintln(deps.Err, i18n.Human("Open this link to verify the code. Connecting enables supported programs on this machine, including future installations."))
				fmt.Fprintln(deps.Err, link)
				fmt.Fprintf(deps.Err, i18n.Human("Verification code: %s\n"), code)
			}
			setup.Fallback = func() {
				fmt.Fprintln(deps.Err, i18n.Human("Login service unavailable. Staying connected in the foreground."))
			}
			o := deploy.PairOptions{Profile: profile, Endpoint: flags.endpoint, Version: deps.Version}
			if !flags.outputSet {
				o.Ready = func(id string) {
					fmt.Fprintf(deps.Err, i18n.Human("Connected to Core as %s. Press Ctrl+C to disconnect.\n"), id)
				}
			}
			data, err := deploy.SetupRuntime(cmd.Context(), o, setup)
			return emitCommand(deps, flags, app.Result{Data: data}, err)
		}}
	f := cmd.Flags()
	f.StringVar(&profile, "profile", "default", i18n.T("Private local pairing profile"))
	f.StringVar(&setup.Name, "name", "", i18n.T("Machine name shown in Core (default: hostname)"))
	f.BoolVar(&setup.NoBrowser, "no-browser", false, i18n.T("Show the verification link without opening a browser"))
	f.BoolVar(&setup.Foreground, "foreground", false, i18n.T("Run here without installing a login service"))
	return cmd
}
