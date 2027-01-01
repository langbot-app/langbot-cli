package command

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/langbot-app/langbot-cli/internal/deploy"
)

func TestRunCredentialsNeverSelectManagement(t *testing.T) {
	for _, token := range []string{"", "test-run-token"} {
		for _, args := range [][]string{
			{"auth", "show-key", "--yes"}, {"whoami"}, {"api", "get", "/api/v1/system/context"}, {"context", "list"},
			{"runtime", "--api-key-stdin"}, {"_native-run", "dir"}, {"_update-check"}, {"--config", "config", "run", "resources", "list"},
			{"--endpoint", "http://localhost", "run", "resources", "list"}, {"--api-key-stdin", "run", "resources", "list"},
			{"__complete", "--context", ""}, {"run", "resources", "list"},
		} {
			var out bytes.Buffer
			code := Execute(t.Context(), args, Dependencies{
				Out: &out, Err: io.Discard, In: &panicReader{}, Transport: panicRoundTripper{},
				DefaultConfigPath: func() (string, error) { panic("run read management config") },
				LookupEnv: func(k string) (string, bool) {
					if k == "LBCTL_RUN_TOKEN" {
						return token, true
					}
					if !strings.HasPrefix(k, "LBCTL_RUN_") {
						t.Fatalf("read management environment key %s", k)
					}
					return "", false
				},
			})
			if code == 0 || strings.Contains(out.String(), "test-run-token") {
				t.Fatalf("args=%v got %d %s", args, code, &out)
			}
		}
	}
}

func TestRuntimeOfflineSchema(t *testing.T) {
	for _, name := range []string{"runtime", "runtime.local", "runtime.trust", "runtime.revoke", "run.input.read", "run.output.upload", "run.skill.read", "run.knowledge.search", "run.tool.describe", "run.workspace.describe", "run.result.read"} {
		got := executeSchemaForTest(t, "schema", "--command", name)
		if got.code != 0 {
			t.Fatalf("schema %s: %v", name, got)
		}
	}
}

func TestRuntimeHelpIsolation(t *testing.T) {
	for _, limited := range []bool{false, true} {
		for _, args := range [][]string{{"--help"}, {"--lang", "zh-Hans", "--help"}, {"run", "knowledge", "read", "--help"}} {
			var out bytes.Buffer
			code := Execute(t.Context(), args, Dependencies{In: &panicReader{}, Out: &out, Err: io.Discard, Transport: panicRoundTripper{},
				DefaultConfigPath: func() (string, error) { panic("help read config") },
				LookupEnv: func(k string) (string, bool) {
					if limited && k == "LBCTL_RUN_TOKEN" {
						return "test-token", true
					}
					if k == "LANGBOT_API_KEY" || k == "LANGBOT_CONFIG" {
						panic("help read credentials")
					}
					return "", false
				}})
			if code != 0 || !strings.Contains(out.String(), "run") {
				t.Fatalf("help %d %s", code, &out)
			}
			if args[0] == "run" {
				for _, arg := range []string{"kb_id", "document_id", "chunk_id"} {
					if !strings.Contains(out.String(), arg) {
						t.Fatalf("usage missing %s: %s", arg, &out)
					}
				}
			} else if strings.Contains(out.String(), "runtime ") == limited {
				t.Fatalf("incorrect command set: %s", &out)
			}
			if limited && (strings.Contains(out.String(), "--context") || strings.Contains(out.String(), "--api-key-stdin")) {
				t.Fatalf("unexpected credentials: %s", &out)
			}
		}
	}
}

func TestNativeRuntimeCLI(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "instance")
	if err := (deploy.Store{Dir: dir}).Write(t.Context(), deploy.Record{Driver: deploy.DriverNative}); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	name := "kimi"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte("preview only"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	run := func(ok bool, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		deps := Dependencies{Out: &out, Err: &out, In: &panicReader{}, Transport: panicRoundTripper{}, LocalDir: dir, DefaultConfigPath: func() (string, error) { panic("local runtime read management context") }}
		code := Execute(t.Context(), append([]string{"runtime", "-o", "json"}, args...), deps)
		if (code == 0) != ok {
			t.Fatalf("%v code %d %s", args, code, &out)
		}
		return strings.ReplaceAll(out.String(), " ", "")
	}
	for _, args := range [][]string{
		{"local", "--endpoint", "http://localhost"},
		{"local", "--name", "foo", "--dir", dir},
		{"trust", "kimi", "--api-key-stdin"},
		{"trust", "kimi", "--spec", "custom.json", "--yes"},
		{"trust", "kimi", "--policy", "", "--yes"},
		{"trust", "kimi", "--policy", "file", "--dir", dir, "--yes"},
		{"revoke", "kimi", "--yes"},
	} {
		run(false, args...)
	}
	if s := run(true, "trust", "kimi", "--dir", dir); !strings.Contains(s, `"saved":false`) {
		t.Fatal(s)
	}
	run(true, "trust", "kimi", "--yes")
	if s := run(true, "local"); !strings.Contains(s, `"approved":true`) {
		t.Fatal(s)
	}
	run(true, "revoke", "kimi", "--yes")
	if s := run(true, "local", "--dir", dir); strings.Contains(s, `"approved":true`) {
		t.Fatal(s)
	}
}
