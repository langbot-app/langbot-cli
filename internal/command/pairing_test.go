package command

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/langbot-app/langbot-cli/internal/deploy"
)

func TestPairingCLI(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("LANGBOT_HOME", home)
	t.Setenv("PATH", bin)
	t.Setenv("LANGBOT_API_KEY", "never-read")
	exe := "opencode"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, exe), []byte("not executed"), 0700); err != nil {
		t.Fatal(err)
	}
	code := "lbp_" + strings.Repeat("q", 32)
	key := "lbd_" + strings.Repeat("b", 43)
	var attempts atomic.Int32
	var connections atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/runtimes/pair/exchange", func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+code {
			t.Error("invalid exchange header")
		}
		fmt.Fprintf(w, `{"code":0,"data":{"runtime_id":"example","workspace_id":"w","credential":%q}}`, key)
	})
	mux.Handle("/api/v1/runtimes/ws", websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		_ = ws.SetDeadline(time.Now().Add(10 * time.Second))
		var h map[string]any
		if ws.Request().Header.Get("Authorization") != "Bearer "+key || websocket.JSON.Receive(ws, &h) != nil {
			t.Error("unexpected websocket")
			return
		}
		expected := "[opencode]"
		if connections.Add(1) > 1 {
			expected = "[]"
		}
		if fmt.Sprint(h["harnesses"]) != expected || fmt.Sprint(h["detected"]) != "[opencode]" {
			t.Error("incorrect programs")
		}
		_ = websocket.JSON.Send(ws, map[string]any{"type": "runtime.ready", "version": 1})
		_ = websocket.JSON.Send(ws, map[string]any{"type": "runtime.revoked"})
	}))
	server := httptest.NewServer(mux)
	defer server.Close()
	run := func(ok bool, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
		defer stop()
		rc := Execute(ctx, append([]string{"runtime", "-o", "json"}, args...), Dependencies{
			In: strings.NewReader(code + "\n"), Out: &out, Err: &out, Transport: panicRoundTripper{},
			DefaultConfigPath: func() (string, error) { panic("loaded a management credential") },
			LookupEnv: func(k string) (string, bool) {
				if k == "LANGBOT_API_KEY" || k == "LANGBOT_CONFIG" {
					panic("read management environment")
				}
				return "", false
			},
		})
		if strings.Contains(out.String(), code) || strings.Contains(out.String(), key) {
			t.Fatal("command printed a secret")
		}
		if (rc == 0) != ok || !json.Valid(out.Bytes()) {
			t.Fatalf("%s returned %d: %s", args[0], rc, out.String())
		}
		return strings.ReplaceAll(out.String(), " ", "")
	}
	for _, args := range [][]string{
		{"pair", "--endpoint", server.URL}, {"pair", "--code-stdin"}, {"pair", "--endpoint", server.URL, "--code-stdin", "--code", code},
		{"pair", "--endpoint", server.URL, "--code", code, "--config", "untrusted"}, {"pair", "--endpoint", server.URL, "--code", code, "--api-key-stdin"},
		{"pair", "--endpoint", server.URL, "--code", code, "--context", "saved"}, {"pair", "--endpoint", server.URL, "--code", code, "--approve", "missing"},
		{"pair", "--endpoint", server.URL, "--code", code, "--profile", "../path"}, {"connect", "--endpoint", server.URL}, {"paired", "--as-member"},
		{"trust", "opencode", "--profile", "default", "--policy", "policy.json"}, {"trust", "opencode", "--profile", "default", "--dir", home},
		{"revoke", "opencode", "--name", "main", "--profile", "default"},
	} {
		run(false, args...)
	}
	if attempts.Load() != 0 {
		t.Fatal("invalid command consumed an invitation")
	}
	if s := run(false, "pair", "--endpoint", server.URL, "--code-stdin", "--approve", "opencode"); !strings.Contains(s, "revoked") {
		t.Fatal(s)
	}
	if s := run(true, "paired"); !strings.Contains(s, `"approved":true`) {
		t.Fatal(s)
	}
	run(false, "pair", "--endpoint", server.URL, "--code", code)
	run(true, "revoke", "opencode", "--profile", "default", "--yes")
	if s := run(false, "connect"); !strings.Contains(s, "revoked") {
		t.Fatal(s)
	}
	if attempts.Load() != 1 || connections.Load() != 2 {
		t.Fatal("unexpected number of attempts")
	}
	run(true, "trust", "opencode", "--profile", "default")
	run(true, "trust", "opencode", "--profile", "default", "--yes")
	run(true, "unpair", "--yes")
	run(false, "paired")
	if s := run(false, "pair", "--endpoint", server.URL, "--code", code, "--profile", "other"); !strings.Contains(s, "revoked") {
		t.Fatal(s)
	}
	run(true, "unpair", "--profile", "other", "--yes")
	if attempts.Load() != 2 || connections.Load() != 3 {
		t.Fatal("missing second profile")
	}
}

func TestSelectPrograms(t *testing.T) {
	programs := []deploy.PairedProgram{{ID: "opencode", Detected: "/tools/opencode", Args: []string{"acp"}}, {ID: "kimi"}}
	for _, value := range []string{"", "opencode", "opencode, kimi"} {
		var log bytes.Buffer
		ids, err := selectPrograms(t.Context(), strings.NewReader(value+"\n"), &log, programs)
		if err != nil || !slices.Equal(ids, approvalIDs(value)) || !strings.Contains(log.String(), "/tools/opencode") || strings.Contains(log.String(), "kimi") {
			t.Fatal(value, err, &log)
		}
	}
	if ids, err := selectPrograms(t.Context(), &panicReader{}, &bytes.Buffer{}, programs[1:]); err != nil || len(ids) > 0 {
		t.Fatal("asked about missing programs")
	}
	if _, err := selectPrograms(t.Context(), strings.NewReader(""), &bytes.Buffer{}, programs); err == nil {
		t.Fatal("expected cancellation")
	}
}

func TestPairedRuntimeSchema(t *testing.T) {
	for _, name := range []string{"pair", "connect", "paired", "unpair"} {
		s := executeSchemaForTest(t, "schema", "--command", "runtime."+name)
		if s.code != 0 {
			t.Fatalf("runtime.%s schema: %+v", name, s)
		}
	}
}
