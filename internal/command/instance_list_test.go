package command

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/langbot-app/langbot-cli/internal/deploy"
)

func TestLocalInstanceListAndStableJSON(t *testing.T) {
	locator := deploy.Locator{Path: filepath.Join(t.TempDir(), "locator.yaml")}
	for _, name := range []string{"first", "second"} {
		dir := writeDeploymentRecord(t, deploy.Record{Driver: deploy.DriverNative, Name: name, DeploymentID: name, Port: 15300, Endpoint: "http://127.0.0.1:15300", CoreVersion: "v4.11.8", ServiceManager: "process", Uninstalled: name == "second"})
		if err := locator.Write(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := locator.Write(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Fatal(err)
	}
	previous := ""
	for _, lang := range []string{"en", "zh-Hans"} {
		var out, diagnostic bytes.Buffer
		deps := Dependencies{Out: &out, Err: &diagnostic, LocalLocatorPath: locator.Path}
		if code := Execute(context.Background(), []string{"list", "--lang", lang, "-o", "json"}, deps); code != 0 {
			t.Fatalf("%d: %s", code, &out)
		}
		var envelope struct {
			Data struct {
				Instances []struct {
					Name, Dir, Status string
					Port              int
					Autostart         *bool
				}
			}
		}
		if err := json.Unmarshal(out.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if len(envelope.Data.Instances) != 3 || envelope.Data.Instances[0].Status != "stopped" || envelope.Data.Instances[1].Status != "not_installed" || envelope.Data.Instances[2].Status != "unknown" {
			t.Fatal(out.String())
		}
		if previous != "" && previous != out.String() {
			t.Fatal("locale changed JSON")
		}
		previous = out.String()
		out.Reset()
		if code := Execute(context.Background(), []string{"list", "--lang", lang}, deps); code != 0 || !strings.Contains(out.String(), "first") || !strings.Contains(out.String(), "15300") {
			t.Fatalf("%d: %s", code, &out)
		}
	}
}

func TestUnknownCommandHelpDoesNotRepeatExecutable(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		var out, diagnostic bytes.Buffer
		code := Execute(context.Background(), []string{"not-a-command", "--lang", lang}, Dependencies{Out: &out, Err: &diagnostic})
		if code == 0 || strings.Contains(out.String(), "lbctl lbctl") || !strings.Contains(out.String(), "lbctl --help") {
			t.Fatalf("%d: %s", code, &out)
		}
	}
}

func TestUpgradeBackupsRemainOfflineAndRenderHumanAndAgentResults(t *testing.T) {
	dir := writeDeploymentRecord(t, deploy.Record{Driver: deploy.DriverNative, Name: "inventory", DeploymentID: "inventory-id", Endpoint: "http://127.0.0.1:15300", CoreVersion: "v4.11.8"})
	for _, path := range []string{"native-20260101T010203.000000001/data", "native-20260101T010203.000000002/failed-data"} {
		if err := os.MkdirAll(filepath.Join(dir, "backups", filepath.FromSlash(path)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	locator := deploy.Locator{Path: filepath.Join(t.TempDir(), "locator.yaml")}
	if err := locator.Write(dir); err != nil {
		t.Fatal(err)
	}
	configPath := writeEnvironmentConfig(t, "http://127.0.0.1:15300", "workspace-a")
	runner := &recordingRunner{}
	requests := 0
	transport := environmentTransport(func(*http.Request) (*http.Response, error) {
		requests++
		return nil, fmt.Errorf("inventory must remain offline")
	})
	home := t.TempDir()
	previous := ""
	for _, lang := range []string{"en", "zh-Hans"} {
		for _, format := range []string{"json", "yaml", ""} {
			var out, diagnostic bytes.Buffer
			deps := Dependencies{Out: &out, Err: &diagnostic, NoticeHome: home, LocalLocatorPath: locator.Path, LocalRunner: runner, Transport: transport, LocalHTTP: &http.Client{Transport: transport}, DefaultConfigPath: func() (string, error) { return configPath, nil }, LookupEnv: func(string) (string, bool) { return "", false }}
			args := []string{"upgrade", "backups", "--dir", dir, "--lang", lang}
			if format != "" {
				args = append(args, "-o", format)
			}
			if code := Execute(context.Background(), args, deps); code != 0 {
				t.Fatalf("exit=%d: %s %s", code, &out, &diagnostic)
			}
			if format == "json" {
				var envelope struct {
					Data struct {
						Backups []deploy.UpgradeBackup
						Partial bool
					}
				}
				if err := json.Unmarshal(out.Bytes(), &envelope); err != nil || len(envelope.Data.Backups) != 2 || !envelope.Data.Partial {
					t.Fatalf("envelope=%+v err=%v %s", envelope, err, &out)
				}
				if previous != "" && previous != out.String() {
					t.Fatal("locale changed protocol fields")
				}
				previous = out.String()
			} else if format == "yaml" {
				if !strings.Contains(out.String(), "metadata_only") || strings.Contains(out.String(), "manifest_payload_bytes:") {
					t.Fatal(out.String())
				}
			} else {
				for _, want := range []string{"native-20260101", "failed-data", "2026-01-01T01:02:03"} {
					if !strings.Contains(strings.ToLower(out.String()), strings.ToLower(want)) {
						t.Fatalf("missing %s: %s", want, &out)
					}
				}
				if lang == "zh-Hans" && (!strings.Contains(out.String(), "未验证备份内容") ||
					!strings.Contains(out.String(), "源版本") || !strings.Contains(out.String(), "部署方式")) {
					t.Fatal(out.String())
				}
				if lang == "en" && !strings.Contains(out.String(), "restoration safety") {
					t.Fatal(out.String())
				}
			}
		}
	}
	for _, selection := range [][]string{{"--name", "inventory"}, {}} {
		var out bytes.Buffer
		args := append([]string{"upgrade", "backups", "-o", "json"}, selection...)
		if code := Execute(context.Background(), args, Dependencies{Out: &out, Err: io.Discard, LocalLocatorPath: locator.Path, DefaultConfigPath: func() (string, error) { return configPath, nil }, Transport: transport, LocalRunner: runner}); code != 0 || !strings.Contains(out.String(), "inventory-id") {
			t.Fatalf("selection %v exit=%d %s", selection, code, &out)
		}
	}
	if requests != 0 || runner.calls != 0 {
		t.Fatalf("external side effects: HTTP=%d runtime=%d", requests, runner.calls)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatalf("inventory wrote first-run state: %v %v", entries, err)
	}
}

func TestUpgradeBackupsSchemaAndArgumentsAreReadOnly(t *testing.T) {
	got := executeSchemaForTest(t, "schema", "--command", "upgrade.backups")
	var envelope schemaEnvelope
	if json.Unmarshal([]byte(got.output), &envelope) != nil || len(envelope.Data.Commands) != 1 {
		t.Fatal(got.output)
	}
	item := envelope.Data.Commands[0]
	if item.Mutating || item.RequiresYes || item.RequiresConnection || !strings.Contains(item.Examples, "upgrade backups --dir") {
		t.Fatal(got.output)
	}
	for _, args := range [][]string{{"--name", "x", "--dir", "x"}, {"--endpoint", "http://127.0.0.1:1"}, {"--api-key-stdin"}, {"--yes"}} {
		var out bytes.Buffer
		if code := Execute(context.Background(), append([]string{"upgrade", "backups", "-o", "json"}, args...), Dependencies{Out: &out, Err: io.Discard}); code != 2 {
			t.Fatalf("args=%v exit=%d %s", args, code, &out)
		}
	}
	root := newRoot(Dependencies{}, &globalFlags{}, nil)
	selected, _, err := root.Find([]string{"upgrade", "backups"})
	if err != nil || lifecycleTelemetryCommand(root, selected) != "" {
		t.Fatal("backup inventory treated as a lifecycle mutation")
	}
}

func TestUpgradeBackupsRespectLocalCredentialIdentityWhenPortsAreReused(t *testing.T) {
	oldDir := writeDeploymentRecord(t, deploy.Record{Driver: deploy.DriverNative, Name: "old", DeploymentID: "old-id", Endpoint: "http://127.0.0.1:15300"})
	newDir := writeDeploymentRecord(t, deploy.Record{Driver: deploy.DriverNative, Name: "new", DeploymentID: "new-id", Endpoint: "http://127.0.0.1:15300"})
	locator := deploy.Locator{Path: filepath.Join(t.TempDir(), "locator.yaml")}
	for _, dir := range []string{oldDir, newDir} {
		if err := locator.Write(dir); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(t.TempDir(), "config.yaml")
	writeContext := func(credential any) {
		data, _ := json.Marshal(map[string]any{"version": 1, "current_context": "old-id", "contexts": map[string]any{"old-id": map[string]any{"endpoint": "http://127.0.0.1:15300", "credential": credential}}})
		if err := os.WriteFile(config, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		credential any
		code       int
		wantDir    string
	}{
		{map[string]any{"type": "local_deployment", "name": deploy.LocalKeyPath(oldDir)}, 0, oldDir},
		{map[string]any{"type": "local_deployment", "name": deploy.LocalKeyPath(newDir)}, 6, ""},
		{map[string]any{"type": "env", "name": "INVENTORY_UNUSED_KEY"}, 6, ""},
	} {
		writeContext(test.credential)
		var out bytes.Buffer
		code := Execute(context.Background(), []string{"upgrade", "backups", "--config", config, "-o", "json"}, Dependencies{Out: &out, Err: io.Discard, LocalLocatorPath: locator.Path, Transport: environmentTransport(func(*http.Request) (*http.Response, error) { t.Fatal("inventory requested Core"); return nil, nil })})
		if code != test.code {
			t.Fatalf("credential=%v exit=%d %s", test.credential, code, &out)
		}
		if test.code == 0 {
			var data map[string]any
			if json.Unmarshal(out.Bytes(), &data) != nil || data["data"].(map[string]any)["dir"] != test.wantDir || data["data"].(map[string]any)["deployment_id"] != "old-id" {
				t.Fatal(out.String())
			}
		}
	}
}
