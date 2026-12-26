package command

import (
	"bytes"
	"io"
	"strings"
	"testing"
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
	for _, name := range []string{"runtime", "runtime.trust", "run.input.read", "run.output.upload", "run.skill.read", "run.knowledge.search"} {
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
