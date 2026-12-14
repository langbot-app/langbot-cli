package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUpgradeOwnedComposeBeforeDefaultProfile(t *testing.T) {
	record, dir := upgradeFixture(t)
	record.Profile = "all"
	legacy := renderComposeLayout(record.Asset.Name, record.CoreVersion, record.Port, filepath.Join(record.DataDir, "box"), *record.InstallPorts, false)
	if strings.Contains(legacy, "langbot_renderer") || !strings.Contains(legacy, `profiles: ["all"]`) {
		t.Fatal("invalid legacy fixture")
	}
	if err := os.WriteFile(record.ComposeFile, composeAutostart([]byte(legacy), record.Autostart), 0600); err != nil {
		t.Fatal(err)
	}
	updated, _, err := ComposeForUpgrade(record, dir, "v4.10.10")
	if err != nil || !strings.Contains(string(updated), `profiles: ["default", "all"]`) {
		t.Fatalf("upgrade did not introduce default profile: %v", err)
	}
}

func TestComposeProfileSelection(t *testing.T) {
	for _, test := range []struct{ profile, declared, want string }{
		{"all", "all\ndefault\n", "default"},
		{"all", "all\n", "all"},
		{"full", "all\ndefault\n", "all"},
		{"basic", "all\ndefault\n", ""},
	} {
		t.Run(test.profile+"-"+test.want, func(t *testing.T) {
			var started bool
			runner := DockerRunner{Exec: func(_ context.Context, _ string, args ...string) (CommandResult, error) {
				if args[0] == "context" {
					return CommandResult{Stdout: "default\tunix:///var/run/docker.sock"}, nil
				}
				if slices.Contains(args, "--profiles") {
					return CommandResult{Stdout: test.declared}, nil
				}
				want := []string{"--context", "default", "compose"}
				if test.want != "" {
					want = append(want, "--profile", test.want)
				}
				want = append(want, "up", "-d")
				if !slices.Equal(args, want) {
					t.Fatalf("args = %v, want %v", args, want)
				}
				started = true
				return CommandResult{}, nil
			}}
			_, err := runner.Compose(context.Background(), Record{Profile: test.profile}, "up", "-d")
			if err != nil || !started {
				t.Fatalf("started=%t err=%v", started, err)
			}
		})
	}
}

func TestComposeProfileProbeFailure(t *testing.T) {
	failure := errors.New("invalid compose configuration")
	runner := DockerRunner{Exec: func(_ context.Context, _ string, args ...string) (CommandResult, error) {
		if args[0] == "context" {
			return CommandResult{Stdout: "default\tunix:///var/run/docker.sock"}, nil
		}
		if slices.Contains(args, "--profiles") {
			return CommandResult{}, failure
		}
		t.Fatalf("unexpected command %v", args)
		return CommandResult{}, nil
	}}
	if _, err := runner.Compose(context.Background(), Record{Profile: "all"}, "up", "-d"); !errors.Is(err, failure) {
		t.Fatalf("err=%v", err)
	}
}
