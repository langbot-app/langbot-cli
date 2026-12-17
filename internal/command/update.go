package command

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/deploy"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/output"
	"github.com/langbot-app/langbot-cli/internal/result"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newUpdateCommand(deps Dependencies, flags *globalFlags) *cobra.Command {
	var check bool
	cmd := &cobra.Command{Use: "update", Aliases: []string{"self-update"}, Short: i18n.T("Update lbctl"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 3*time.Minute)
			defer cancel()
			value, err := (deploy.Updater{Client: deps.LocalHTTP}).Update(ctx, deps.Version, check)
			if err != nil {
				err = result.New("server", err.Error())
			}
			return emitCommand(deps, flags, app.Result{Data: value}, err)
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, i18n.T("Check for updates without installing"))
	return cmd
}

func passiveUpdateNotice(deps Dependencies, flags *globalFlags) {
	if flags.commandPath == "status" || flags.commandPath == "upgrade.backups" {
		return
	}
	file, ok := deps.Err.(*os.File)
	if !ok || !term.IsTerminal(int(file.Fd())) {
		return
	}
	if value, _ := deps.LookupEnv("LBCTL_NO_UPDATE_CHECK"); value == "1" {
		return
	}
	if value, _ := deps.LookupEnv("CI"); value != "" {
		return
	}
	if flags.output == "json" || flags.output == "yaml" {
		return
	}
	cache := deploy.ReadUpdateCache()
	notices := []string{}
	if comparison, err := deploy.CompareReleaseVersions("v"+strings.TrimPrefix(deps.Version, "v"), cache.LBCTL); err == nil && comparison < 0 {
		notices = append(notices, "lbctl "+deps.Version+" → "+cache.LBCTL+" (lbctl update)")
	}
	notices = append(notices, coreUpgradeNotices(cache)...)
	if len(notices) > 0 {
		fmt.Fprintln(deps.Err, strings.Join(notices, "\n"))
	}
	_ = deploy.StartUpdateRefresh()
}

func coreUpgradeNotices(cache deploy.UpdateCache) []string {
	var notices []string
	for _, dir := range slices.Sorted(maps.Keys(cache.Instances)) {
		if comparison, err := deploy.CompareReleaseVersions(cache.Instances[dir], cache.Core); err != nil || comparison >= 0 {
			continue
		}
		if strings.IndexFunc(dir, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			continue
		}
		// An upgrade or uninstall can precede the next daily cache refresh.
		current := deploy.InstalledUpgradeVersion(dir)
		if comparison, err := deploy.CompareReleaseVersions(current, cache.Core); err == nil && comparison < 0 {
			notices = append(notices, fmt.Sprintf("Core %s → %s (lbctl upgrade --dir %s --version %s --dry-run)",
				current, cache.Core, output.QuoteCommandArg(dir), cache.Core))
		}
	}
	return notices
}
