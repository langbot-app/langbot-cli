package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/langbot-app/langbot-cli/internal/deploy"
	"github.com/langbot-app/langbot-cli/internal/result"
)

type lifecycleTestRunner struct {
	authConfig string
	mu         sync.Mutex
	state      string
	port       int
	calls      []string
	// startingAfterUp makes ps report the runtime healthcheck as "starting"
	// for this many polls after up/restart, like the official Compose file.
	startingAfterUp int
	startingPolls   int
}

func (r *lifecycleTestRunner) Docker(_ context.Context, args ...string) (deploy.CommandResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	joined := strings.Join(args, " ")
	r.calls = append(r.calls, "docker "+joined)
	switch {
	case strings.HasPrefix(joined, "run --rm --network none --user 0:0 --mount "):
		if r.authConfig != "" {
			return deploy.CommandResult{Stdout: r.authConfig}, nil
		}
		return deploy.CommandResult{Stdout: "api: {}\n"}, nil
	case joined == "--version":
		return deploy.CommandResult{Stdout: "Docker version 29"}, nil
	case strings.HasPrefix(joined, "info "):
		return deploy.CommandResult{Stdout: "29.7.2"}, nil
	case joined == "compose version --short":
		return deploy.CommandResult{Stdout: "5.5.1"}, nil
	case strings.HasPrefix(joined, "pull "):
		return deploy.CommandResult{}, nil
	case strings.HasPrefix(joined, "ps -a --filter "), strings.HasPrefix(joined, "network ls --filter "):
		return deploy.CommandResult{}, nil
	case strings.HasPrefix(joined, "image inspect "):
		return deploy.CommandResult{Stdout: `["rockchin/langbot@sha256:` + strings.Repeat("a", 64) + `"]`}, nil
	default:
		return deploy.CommandResult{}, fmt.Errorf("unexpected docker call: %s", joined)
	}
}

func (r *lifecycleTestRunner) Compose(_ context.Context, _ deploy.Record, args ...string) (deploy.CommandResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	joined := strings.Join(args, " ")
	r.calls = append(r.calls, "compose "+joined)
	switch {
	case joined == "config --services":
		return deploy.CommandResult{Stdout: "langbot\nlangbot_plugin_runtime\nlangbot_box\n"}, nil
	case joined == "config --format json":
		return deploy.CommandResult{Stdout: `{"services":{"langbot":{"environment":{}}}}`}, nil
	case joined == "port langbot 5300":
		return deploy.CommandResult{Stdout: fmt.Sprintf("0.0.0.0:%d\n", r.port)}, nil
	case joined == "up -d":
		r.state = "running"
		r.startingPolls = r.startingAfterUp
		return deploy.CommandResult{}, nil
	case joined == "stop":
		r.state = "stopped"
		return deploy.CommandResult{}, nil
	case joined == "restart":
		r.state = "running"
		r.startingPolls = r.startingAfterUp
		return deploy.CommandResult{}, nil
	case joined == "ps --format json":
		state := "exited"
		if r.state == "running" {
			state = "running"
		}
		health := ""
		if r.state == "running" && r.startingPolls > 0 {
			r.startingPolls--
			health = "starting"
		}
		return deploy.CommandResult{Stdout: fmt.Sprintf(`[{"Name":"langbot","Service":"langbot","State":%q},{"Name":"runtime","Service":"langbot_plugin_runtime","State":%q,"Health":%q}]`, state, state, health)}, nil
	case strings.HasPrefix(joined, "logs "):
		return deploy.CommandResult{Stdout: "first\nsecond\n"}, nil
	default:
		return deploy.CommandResult{}, fmt.Errorf("unexpected compose call: %s", joined)
	}
}

func (r *lifecycleTestRunner) ComposeStream(_ context.Context, _ deploy.Record, stdout, _ io.Writer, _ ...string) error {
	_, err := io.WriteString(stdout, "first\nsecond\n")
	return err
}

func (r *lifecycleTestRunner) isRunning() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state == "running"
}

type lifecycleTransport struct {
	runner  *lifecycleTestRunner
	edition string
	version string
}

func (t lifecycleTransport) RoundTrip(*http.Request) (*http.Response, error) {
	if !t.runner.isRunning() {
		return nil, errors.New("connection refused")
	}
	edition := t.edition
	if edition == "" {
		edition = "community"
	}
	version := t.version
	if version == "" {
		version = "v4.10.10"
	}
	body := fmt.Sprintf(`{"code":0,"data":{"version":%q,"edition":%q,"instance_uuid":"instance-local","workspace_uuid":"workspace-local","api_key_id":"key-local","permissions":[],"schema_version":1,"operations":{}},"msg":"ok"}`, version, edition)
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestInstallAndLifecycleCommands(t *testing.T) {
	port := freeLifecyclePort(t)
	root := t.TempDir()
	dir := filepath.Join(root, "deployment")
	runner := &lifecycleTestRunner{state: "stopped", port: port}
	service := New(Dependencies{
		LocalDir: dir, LocalLocatorPath: filepath.Join(root, "locator.yaml"), LocalRunner: runner,
		Version:   "0.4.1",
		Transport: lifecycleTransport{runner: runner}, LocalHTTP: &http.Client{Transport: lifecycleTransport{runner: runner}},
		LatestRelease:     func(context.Context) (string, error) { return "v4.10.10", nil },
		DefaultConfigPath: func() (string, error) { return filepath.Join(root, "config.yaml"), nil },
	})
	installed, err := service.Install(context.Background(), InstallOptions{ImageRepository: deploy.DefaultImageRepository, Profile: "basic", Port: port, PluginDebugPort: new(int), AdapterPorts: []string{"none"}})
	if err != nil {
		t.Fatalf("Install() error = %v, data = %#v", err, installed.Data)
	}
	record, err := (deploy.Store{Dir: dir}).Read()
	if err != nil || record.CoreVersion != "v4.10.10" || record.Asset.Digest != "sha256:"+strings.Repeat("a", 64) {
		t.Fatalf("record = %+v, err = %v", record, err)
	}
	if data, _ := os.ReadFile(record.ComposeFile); strings.Contains(string(data), ":latest") {
		t.Fatal("compose 不应该使用 latest")
	}
	t.Run("Docker backend selection boundaries", func(t *testing.T) {
		for _, tc := range []struct{ dir, backend, message string }{{t.TempDir(), "host", "host"}, {dir, "off", "LANGBOT_BOX_ENABLED"}} {
			for _, dryRun := range []bool{false, true} {
				start := len(runner.calls)
				_, err := service.Install(context.Background(), InstallOptions{Dir: tc.dir, Driver: deploy.DriverDockerCompose, BoxBackend: tc.backend, DryRun: dryRun})
				if err == nil || !strings.Contains(err.Error(), tc.message) || len(runner.calls) != start {
					t.Fatalf("backend=%s dry_run=%t: err=%v calls=%v", tc.backend, dryRun, err, runner.calls[start:])
				}
			}
		}
	})
	t.Run("configuration restart receipt", func(t *testing.T) {
		if err := os.MkdirAll(record.DataDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(record.DataDir, "config.yaml"), []byte("box: {backend: local}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			backend string
			restart bool
		}{{"docker", false}, {"local", true}} {
			start := len(runner.calls)
			reply, err := service.SystemConfig(context.Background(), SystemConfigOptions{CheckOptions: CheckOptions{LocalDir: dir}, Action: "set", Key: "box.backend", Value: tc.backend, Restart: tc.restart})
			if err != nil {
				t.Fatal(err)
			}
			data := reply.Data.(map[string]any)
			actual := false
			for _, call := range runner.calls[start:] {
				if call == "compose restart" {
					actual = true
				}
			}
			if actual != tc.restart || data["restart_required"] != !tc.restart || data["restarted"] != tc.restart {
				t.Fatalf("restart=%v calls=%v result=%v", tc.restart, runner.calls[start:], data)
			}
		}
	})
	t.Run("unchanged Core-formatted settings preserve backup", func(t *testing.T) {
		path := filepath.Join(record.DataDir, "config.yaml")
		files := map[string]string{path: "api:\n    port: 5300\nbox:\n    backend: 'local'\n    runtime:\n        endpoint: \"\"\n", path + ".bak": "box: {backend: host}\n"}
		if err := os.MkdirAll(record.DataDir, 0700); err != nil {
			t.Fatal(err)
		}
		for name, content := range files {
			if err := os.WriteFile(name, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for key, value := range map[string]string{"box.backend": "local", "box.runtime.endpoint": ""} {
			reply, err := service.SystemConfig(context.Background(), SystemConfigOptions{CheckOptions: CheckOptions{LocalDir: dir}, Action: "set", Key: key, Value: value, Restart: true})
			if err != nil {
				t.Fatal(err)
			}
			data := reply.Data.(map[string]any)
			if data["restart_required"] != false || data["restarted"] != false {
				t.Fatalf("%s: %v", key, data)
			}
			for name, content := range files {
				got, err := os.ReadFile(name)
				if err != nil || string(got) != content {
					t.Fatalf("%s changed after setting %s: %v", name, key, err)
				}
			}
		}
	})
	environment, err := os.ReadFile(record.EnvFile)
	if err != nil || !strings.Contains(string(environment), "LANGBOT_DEPLOY_SOURCE=lbctl\nLANGBOT_DEPLOY_TOOL_VERSION=0.4.1\n") {
		t.Fatalf("install environment = %s, %v", environment, err)
	}
	options := LifecycleOptions{CheckOptions: CheckOptions{Endpoint: record.Endpoint, EndpointSet: true}}
	stopped, err := service.Stop(context.Background(), options)
	if err != nil || actionStatus(stopped) != "stopped" {
		t.Fatalf("Stop() = %#v, %v", stopped.Data, err)
	}
	started, err := service.Start(context.Background(), options)
	if err != nil || actionStatus(started) != "running" {
		t.Fatalf("Start() = %#v, %v", started.Data, err)
	}
	restarted, err := service.Restart(context.Background(), options)
	if err != nil || actionStatus(restarted) != "running" {
		t.Fatalf("Restart() = %#v, %v", restarted.Data, err)
	}
	logs, err := service.LocalLogs(context.Background(), LocalLogsOptions{CheckOptions: options.CheckOptions, Tail: 20})
	if err != nil || logs.Data.(map[string]any)["count"] != 2 {
		t.Fatalf("LocalLogs() = %#v, %v", logs.Data, err)
	}
}

func TestStartAndRestartWaitForComposeHealthchecks(t *testing.T) {
	previousInterval := composeServicePollInterval
	composeServicePollInterval = time.Millisecond
	t.Cleanup(func() { composeServicePollInterval = previousInterval })
	port := freeLifecyclePort(t)
	root := t.TempDir()
	dir := filepath.Join(root, "deployment")
	runner := &lifecycleTestRunner{state: "stopped", port: port}
	service := New(Dependencies{
		LocalDir: dir, LocalLocatorPath: filepath.Join(root, "locator.yaml"), LocalRunner: runner,
		Version:   "0.4.1",
		Transport: lifecycleTransport{runner: runner}, LocalHTTP: &http.Client{Transport: lifecycleTransport{runner: runner}},
		LatestRelease:     func(context.Context) (string, error) { return "v4.10.10", nil },
		DefaultConfigPath: func() (string, error) { return filepath.Join(root, "config.yaml"), nil },
	})
	if _, err := service.Install(context.Background(), InstallOptions{ImageRepository: deploy.DefaultImageRepository, Profile: "basic", Port: port, PluginDebugPort: new(int), AdapterPorts: []string{"none"}}); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	record, err := (deploy.Store{Dir: dir}).Read()
	if err != nil {
		t.Fatal(err)
	}
	options := LifecycleOptions{CheckOptions: CheckOptions{Endpoint: record.Endpoint, EndpointSet: true}}
	runner.startingAfterUp = 3
	restarted, err := service.Restart(context.Background(), options)
	if err != nil || actionStatus(restarted) != "running" {
		t.Fatalf("Restart() = %#v, %v", restarted.Data, err)
	}
	if _, err := service.Stop(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	started, err := service.Start(context.Background(), options)
	if err != nil || actionStatus(started) != "running" {
		t.Fatalf("Start() = %#v, %v", started.Data, err)
	}
	if runner.startingPolls != 0 {
		t.Fatalf("starting polls left = %d", runner.startingPolls)
	}
}

func TestInstallDryRunDoesNotWriteOrPull(t *testing.T) {
	port := freeLifecyclePort(t)
	root := t.TempDir()
	dir := filepath.Join(root, "deployment")
	runner := &lifecycleTestRunner{port: port}
	service := New(Dependencies{LocalDir: dir, LocalLocatorPath: filepath.Join(root, "locator.yaml"), LocalRunner: runner, LatestRelease: func(context.Context) (string, error) { return "v4.10.10", nil }})
	resultValue, err := service.Install(context.Background(), InstallOptions{DryRun: true, Port: port, PluginDebugPort: new(int), AdapterPorts: []string{"none"}})
	if err != nil || resultValue.Data.(map[string]any)["dry_run"] != true {
		t.Fatalf("Install(dry-run) = %#v, %v", resultValue.Data, err)
	}
	if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
		t.Fatalf("dry-run 不应该创建目录: %v", statErr)
	}
	for _, call := range runner.calls {
		if strings.HasPrefix(call, "docker pull ") {
			t.Fatal("dry-run 不应该拉取镜像")
		}
	}
}

func TestLifecycleRejectsCloudWithoutDockerMutation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "deployment")
	runner := &lifecycleTestRunner{state: "running"}
	record := deploy.Record{DeploymentID: "local-test", Driver: deploy.DriverDockerCompose, Profile: "basic", ComposeProject: "langbot", ComposeFile: filepath.Join(root, "compose.yaml"), Endpoint: "http://127.0.0.1:15300", Port: 15300}
	if err := os.WriteFile(record.ComposeFile, []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (deploy.Store{Dir: dir}).Write(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	service := New(Dependencies{
		LocalDir: dir, LocalRunner: runner, Transport: lifecycleTransport{runner: runner, edition: "cloud"},
		DefaultConfigPath: func() (string, error) { return filepath.Join(root, "config.yaml"), nil },
	})
	_, err := service.Stop(context.Background(), LifecycleOptions{CheckOptions: CheckOptions{Endpoint: record.Endpoint, EndpointSet: true}})
	if result.AsError(err).Kind != "precondition" {
		t.Fatalf("Stop(cloud) error = %v", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("cloud context 不应调用 Docker: %v", runner.calls)
	}
}

func TestLifecycleRejectsFailedServiceDiscoveryBeforeDockerMutation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "deployment")
	runner := &lifecycleTestRunner{state: "running"}
	record := deploy.Record{DeploymentID: "local-test", Driver: deploy.DriverDockerCompose, Profile: "basic", ComposeProject: "langbot", ComposeFile: filepath.Join(root, "compose.yaml"), Endpoint: "http://127.0.0.1:15300", Port: 15300}
	if err := os.WriteFile(record.ComposeFile, []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (deploy.Store{Dir: dir}).Write(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	transport := taskRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusInternalServerError, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"code":500,"msg":"failed"}`))}, nil
	})
	service := New(Dependencies{LocalDir: dir, LocalRunner: runner, Transport: transport, DefaultConfigPath: func() (string, error) { return filepath.Join(root, "config.yaml"), nil }})
	_, err := service.Stop(context.Background(), LifecycleOptions{CheckOptions: CheckOptions{Endpoint: record.Endpoint, EndpointSet: true}})
	if result.AsError(err).Kind != "server" || len(runner.calls) != 0 {
		t.Fatalf("Stop() should reject failed discovery before Docker: error=%v calls=%v", err, runner.calls)
	}
}

func TestRestartStoppedDeploymentDoesNotStart(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "deployment")
	runner := &lifecycleTestRunner{state: "stopped"}
	record := deploy.Record{DeploymentID: "local-test", Driver: deploy.DriverDockerCompose, Profile: "basic", ComposeProject: "langbot", ComposeFile: filepath.Join(root, "compose.yaml"), Endpoint: "http://127.0.0.1:15300", Port: 15300}
	if err := os.WriteFile(record.ComposeFile, []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (deploy.Store{Dir: dir}).Write(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	service := New(Dependencies{
		LocalDir: dir, LocalRunner: runner, Transport: lifecycleTransport{runner: runner},
		LocalHTTP:         &http.Client{Transport: lifecycleTransport{runner: runner}},
		DefaultConfigPath: func() (string, error) { return filepath.Join(root, "config.yaml"), nil },
	})
	_, err := service.Restart(context.Background(), LifecycleOptions{CheckOptions: CheckOptions{Endpoint: record.Endpoint, EndpointSet: true}})
	if result.AsError(err).Kind != "precondition" || runner.isRunning() {
		t.Fatalf("Restart(stopped) error = %v, running = %v", err, runner.isRunning())
	}
}

func TestAdoptRequiresLocalEndpointAndMatchingPublishedPort(t *testing.T) {
	port := freeLifecyclePort(t)
	root := t.TempDir()
	composeFile := filepath.Join(root, "compose.yaml")
	if err := os.WriteFile(composeFile, []byte("services:\n  langbot:\n    image: rockchin/langbot:v4.10.10\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	runner := &lifecycleTestRunner{state: "running", port: port}
	service := New(Dependencies{
		LocalDir: filepath.Join(root, "record"), LocalLocatorPath: filepath.Join(root, "locator.yaml"), LocalRunner: runner,
		Transport: lifecycleTransport{runner: runner}, DefaultConfigPath: func() (string, error) { return filepath.Join(root, "config.yaml"), nil },
	})
	if _, err := service.Adopt(context.Background(), AdoptOptions{ComposeFile: composeFile, ComposeProject: "langbot", Endpoint: "https://remote.example"}); result.AsError(err).Kind != "precondition" {
		t.Fatalf("remote adopt error = %v", err)
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	adopted, err := service.Adopt(context.Background(), AdoptOptions{ComposeFile: composeFile, ComposeProject: "langbot", Endpoint: endpoint})
	if err != nil || adopted.Data.(map[string]any)["changed"] != true {
		t.Fatalf("Adopt() = %#v, %v", adopted.Data, err)
	}
	record, err := (deploy.Store{Dir: filepath.Join(root, "record")}).Read()
	if err != nil || record.Endpoint != endpoint {
		t.Fatalf("record = %+v, err = %v", record, err)
	}
	if returned := adopted.Data.(map[string]any)["record"].(deploy.Record); !reflect.DeepEqual(returned, record) {
		t.Fatalf("adopt response differs from persisted record: %+v != %+v", returned, record)
	}
	unchanged, err := service.Adopt(context.Background(), AdoptOptions{ComposeFile: composeFile, ComposeProject: "langbot", Endpoint: endpoint})
	if err != nil || unchanged.Data.(map[string]any)["changed"] != false {
		t.Fatalf("unchanged adopt = %+v, %v", unchanged.Data, err)
	}
	if err := os.WriteFile(composeFile, []byte("services: {}\n# explicitly confirmed edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	refreshed, err := service.Adopt(context.Background(), AdoptOptions{ComposeFile: composeFile, ComposeProject: "langbot", Endpoint: endpoint})
	if err != nil || refreshed.Data.(map[string]any)["changed"] != true {
		t.Fatalf("refresh adopt = %+v, %v", refreshed.Data, err)
	}
	updated, err := (deploy.Store{Dir: filepath.Join(root, "record")}).Read()
	if err != nil || updated.Asset.Digest == record.Asset.Digest || updated.DeploymentID != record.DeploymentID {
		t.Fatalf("adopt did not refresh the asset while preserving identity: %+v, %v", updated, err)
	}
	if returned := refreshed.Data.(map[string]any)["record"].(deploy.Record); !reflect.DeepEqual(returned, updated) {
		t.Fatalf("refreshed adopt response differs from persisted record: %+v != %+v", returned, updated)
	}
}

func TestDirectoryDiagnosticsUseSelectedDeployment(t *testing.T) {
	dir := t.TempDir()
	record := deploy.Record{DeploymentID: "selected", Endpoint: "http://127.0.0.1:5331", Port: 5331, Driver: deploy.DriverDockerCompose, ComposeProject: "selected", ComposeFile: filepath.Join(dir, "compose.yaml"), Profile: "basic"}
	if err := (deploy.Store{Dir: dir}).Write(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	runner := &lifecycleTestRunner{state: "running", port: record.Port}
	service := New(Dependencies{LocalDir: t.TempDir(), LocalRunner: runner, Transport: lifecycleTransport{runner: runner}})
	t.Setenv("LANGBOT_ENDPOINT", "https://other.invalid")
	t.Setenv("LANGBOT_API_KEY", "other-context-key")
	options := CheckOptions{LocalDir: dir}
	resolved, err := service.discoverActiveEnvironment(context.Background(), options, false)
	if err != nil || resolved.Environment.Runtime.Dir != dir || resolved.Environment.Name != record.DeploymentID || resolved.Connection.Endpoint != record.Endpoint || resolved.Connection.CredentialSource != "" {
		t.Fatalf("directory discovery = %+v, err = %v", resolved.Environment, err)
	}
	options.EndpointSet = true
	if _, err := service.discoverActiveEnvironment(context.Background(), options, false); err == nil || result.AsError(err).Kind != "input" {
		t.Fatalf("conflicting target error = %v", err)
	}
}

func TestFollowLogsUsesJSONLines(t *testing.T) {
	port := freeLifecyclePort(t)
	root := t.TempDir()
	dir := filepath.Join(root, "deployment")
	runner := &lifecycleTestRunner{state: "running", port: port}
	record := deploy.Record{DeploymentID: "local-test", Driver: deploy.DriverDockerCompose, Profile: "basic", ComposeProject: "langbot", ComposeFile: filepath.Join(root, "compose.yaml"), Endpoint: fmt.Sprintf("http://127.0.0.1:%d", port), Port: port}
	if err := os.WriteFile(record.ComposeFile, []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (deploy.Store{Dir: dir}).Write(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	service := New(Dependencies{LocalDir: dir, LocalRunner: runner, Transport: lifecycleTransport{runner: runner}, LocalLogOut: &out, DefaultConfigPath: func() (string, error) { return filepath.Join(root, "config.yaml"), nil }})
	err := service.FollowLocalLogs(context.Background(), LocalLogsOptions{CheckOptions: CheckOptions{Endpoint: record.Endpoint, EndpointSet: true}, Tail: 20, Follow: true, Format: "json"})
	if err != nil || strings.Count(strings.TrimSpace(out.String()), "\n") != 1 || !strings.Contains(out.String(), `"line":"first"`) {
		t.Fatalf("FollowLocalLogs() output = %q, err = %v", out.String(), err)
	}
}

func TestFollowLogLinesJoinFragmentsBeforeRedacting(t *testing.T) {
	for _, format := range []string{"human", "json"} {
		t.Run(format, func(t *testing.T) {
			var dest bytes.Buffer
			secrets := []string{"fixture-token"}
			writer := newSanitizedLineWriter(&dest, secrets)
			if format == "json" {
				writer = newJSONLineWriter(&dest, "langbot", secrets)
			}
			for _, block := range []string{"first\r", "\n\nsecond fixture-", "token\nlast\r"} {
				if n, err := writer.Write([]byte(block)); err != nil || n != len(block) {
					t.Fatalf("write returned %d, %v", n, err)
				}
			}
			if err := writer.Flush(); err != nil {
				t.Fatal(err)
			}
			if err := writer.Flush(); err != nil {
				t.Fatal(err)
			}
			got := strings.Split(strings.TrimSuffix(dest.String(), "\n"), "\n")
			if format == "json" {
				for i, entry := range got {
					var event struct{ Service, Line string }
					if err := json.Unmarshal([]byte(entry), &event); err != nil || event.Service != "langbot" {
						t.Fatalf("invalid log event %q: %v", entry, err)
					}
					got[i] = event.Line
				}
			}
			want := []string{"first", "", "second [REDACTED]", "last\r"}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("lines = %#v, want %#v", got, want)
			}
		})
	}
}

func TestSplitLogLinesKeepsEntriesAfterLongRecords(t *testing.T) {
	prefix := strings.Repeat("x", 70<<10)
	log := "first\r\n" + prefix + " fixture-token\r\n\n\x1b[31mfailed\x1b[0m"
	want := []string{"first", prefix + " [REDACTED]", "", "failed"}
	got := splitLogLines(log, []string{"fixture-token"})
	if len(got) != len(want) {
		t.Fatalf("splitLogLines returned %d lines, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("unexpected contents on line %d", i+1)
		}
	}
}

func TestLogSanitizationRemovesANSIAndKnownTokens(t *testing.T) {
	line := sanitizeLogLine(`\u001b[31mfailed secret-token\u001b[0m`, []string{"secret-token"})
	if line != "failed [REDACTED]" {
		t.Fatalf("sanitized line = %q", line)
	}
}

func freeLifecyclePort(t *testing.T) int {
	t.Helper()
	var port int
	reserveLifecyclePorts(t, &port)
	return port
}

func reserveLifecyclePorts(t *testing.T, ports ...*int) {
	t.Helper()
	// Hold the wildcard listeners together so HTTP and debug cannot get the same port.
	for _, port := range ports {
		listener, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		*port = listener.Addr().(*net.TCPAddr).Port
	}
}

func actionStatus(value Result) string {
	data, _ := value.Data.(map[string]any)
	status, _ := data["status"].(deploy.StatusResult)
	return status.Status
}
