package command

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/deploy"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
	"github.com/spf13/cobra"
)

func addPairingCommands(root *cobra.Command, deps Dependencies, flags *globalFlags) {
	for _, item := range []struct{ action, short, example string }{
		{"pair", "Pair this machine with Core and stay connected in the foreground", "lbctl runtime pair --endpoint https://core.example --code <one-time-code>\nlbctl runtime pair --endpoint https://core.example --code-stdin --approve codex,opencode"},
		{"connect", "Reconnect a paired machine in the foreground", "lbctl runtime connect"},
		{"paired", "Show this profile's local programs and approvals without connecting", "lbctl runtime paired -o json"},
		{"unpair", "Forget this local connection. Revoke the device separately in Core", "lbctl runtime unpair --yes"},
	} {
		var options deploy.PairOptions
		var approve string
		var fromStdin bool
		cmd := &cobra.Command{Use: item.action, Short: i18n.T(item.short), Example: item.example, Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				if flags.apiKeyStdin || flags.contextSet || flags.configSet || flags.asMember || flags.timeoutSet || flags.endpointSet != (item.action == "pair") {
					return result.New("input", "Only runtime pair accepts --endpoint. Do not pass management credentials")
				}
				options.Action, options.Version = item.action, deps.Version
				if item.action == "pair" {
					if fromStdin == cmd.Flags().Changed("code") {
						return result.New("input", "Supply one pairing code with --code or --code-stdin")
					}
					options.Endpoint = flags.endpoint
					if fromStdin {
						code, err := app.RuntimeCredential(cmd.Context(), deps.In, "")
						if err != nil {
							return result.New("input", "Read a single pairing code from stdin and close the stream")
						}
						options.Code = code
					}
					options.Select = func(programs []deploy.PairedProgram) ([]string, error) {
						if !cmd.Flags().Changed("approve") && !fromStdin && inputTTY(deps) && !flags.outputSet {
							return selectPrograms(cmd.Context(), deps.In, deps.Err, programs)
						}
						return approvalIDs(approve), nil
					}
				}
				if !flags.outputSet {
					options.Ready = func(id string) {
						fmt.Fprintf(deps.Err, i18n.Human("Connected to Core as %s. Press Ctrl+C to disconnect.\n"), id)
					}
				}
				data, err := deploy.PairedRuntime(cmd.Context(), options)
				return emitCommand(deps, flags, app.Result{Data: data}, err)
			},
		}
		cmd.Flags().StringVar(&options.Profile, "profile", "default", i18n.T("Private local pairing profile"))
		switch item.action {
		case "pair":
			cmd.Long = i18n.T("Use the single-use command from the Runtimes page. Review the detected executables before granting access. Press Enter to connect without approvals. In scripts, use --code-stdin and optionally --approve. This process stays in the foreground.")
			cmd.Flags().StringVar(&options.Code, "code", "", i18n.T("One-time pairing code from Core"))
			cmd.Flags().BoolVar(&fromStdin, "code-stdin", false, i18n.T("Read the one-time pairing code from stdin"))
			cmd.Flags().StringVar(&approve, "approve", "", i18n.T("Approve these detected program IDs, separated by commas"))
		case "unpair":
			cmd.Flags().BoolVar(&options.Yes, "yes", false, i18n.T("Disconnect and delete the local credential. Keep the working files"))
		}
		root.AddCommand(cmd)
	}
}

func approvalIDs(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	ids := strings.Split(value, ",")
	for i := range ids {
		ids[i] = strings.TrimSpace(ids[i])
	}
	return ids
}

func selectPrograms(ctx context.Context, in io.Reader, out io.Writer, programs []deploy.PairedProgram) ([]string, error) {
	found := false
	for _, program := range programs {
		if program.Detected != "" {
			fmt.Fprintf(out, "  %s   %q %s\n", program.ID, program.Detected, strings.Join(program.Args, " "))
			found = true
		}
	}
	if !found {
		fmt.Fprintln(out, i18n.Human("No supported program detected. Pairing without approvals."))
		return nil, nil
	}
	fmt.Fprintln(out, i18n.Human("Approved programs run as this OS account. Enter the IDs to approve, separated by commas. Press Enter to approve none."))
	type answer struct {
		line string
		err  error
	}
	done := make(chan answer, 1)
	go func() {
		line, err := bufio.NewReader(io.LimitReader(in, 1024)).ReadString('\n')
		done <- answer{line, err}
	}()
	select {
	case <-ctx.Done():
		return nil, result.New("input", "Pairing cancelled")
	case a := <-done:
		if a.err != nil {
			return nil, result.New("input", "Pairing cancelled")
		}
		return approvalIDs(a.line), nil
	}
}
