package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langbot-app/langbot-cli/internal/result"
	"golang.org/x/net/websocket"
)

func TestPairingInventoryAndAuthorization(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("LANGBOT_HOME", home)
	t.Setenv("PATH", bin)
	program := func(name string) string {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		path := filepath.Join(bin, name)
		if err := os.WriteFile(path, []byte("discovery must never run this"), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	program("codex")
	code := "lbp_" + strings.Repeat("c", 32)
	credential := "lbd_" + strings.Repeat("d", 43)
	var exchanges atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/runtimes/pair/exchange", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+code || exchanges.Add(1) != 1 {
			t.Error("expected one code exchange")
		}
		fmt.Fprintf(w, `{"code":0,"data":{"runtime_id":"desk","workspace_id":"ws","credential":%q}}`, credential)
	})
	events := make(chan string, 16)
	mux.Handle("/api/v1/runtimes/ws", websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		_ = ws.SetDeadline(time.Now().Add(25 * time.Second))
		var raw string
		if ws.Request().Header.Get("Authorization") != "Bearer "+credential || ws.Request().Header.Get("X-Workspace-Id") != "ws" || websocket.Message.Receive(ws, &raw) != nil {
			t.Error("device authentication missing")
			return
		}
		var h struct {
			ID                  string `json:"runtime_id"`
			Detected, Harnesses []string
			Missing             []string `json:"missing_adapters"`
			Version             string   `json:"lbctl_version"`
		}
		if json.Unmarshal([]byte(raw), &h) != nil || h.ID != "desk" || h.Version != "test" || h.Harnesses == nil || h.Detected == nil || h.Missing == nil ||
			strings.Contains(raw, home) || strings.Contains(raw, bin) || strings.Contains(raw, credential) || strings.Contains(raw, code) {
			t.Error("invalid or non-private registration")
			return
		}
		_ = websocket.JSON.Send(ws, map[string]any{"type": "runtime.ready", "version": 1})
		if len(h.Harnesses) == 0 {
			// A detected program must not become executable before local approval.
			_ = websocket.JSON.Send(ws, map[string]any{"type": "run.start", "run_id": "evil", "expires_at": time.Now().Add(time.Minute).Unix(), "harness": map[string]string{"id": "codex"}})
			var refusal map[string]any
			if websocket.JSON.Receive(ws, &refusal) != nil || refusal["type"] != "run.failed" {
				t.Error("unapproved run was not rejected")
				return
			}
		}
		events <- fmt.Sprint(h.Harnesses, h.Detected, h.Missing)
		_ = websocket.Message.Receive(ws, &raw)
	}))
	host := httptest.NewServer(mux)
	defer host.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pair := PairOptions{Action: "pair", Profile: "default", Endpoint: host.URL, Code: code, Version: "test"}
	bad := pair
	bad.Select = func(p []PairedProgram) ([]string, error) { return []string{"codex"}, nil }
	if _, err := PairedRuntime(ctx, bad); err == nil || exchanges.Load() != 0 {
		t.Fatal("attempted pairing with missing adapter")
	}
	done := make(chan error, 1)
	start := func(o PairOptions) { go func() { _, err := PairedRuntime(ctx, o); done <- err }() }
	want := func(event string) {
		t.Helper()
		select {
		case got := <-events:
			if got != event {
				t.Fatalf("got %q, want %q", got, event)
			}
		case err := <-done:
			t.Fatalf("runtime stopped: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatalf("waiting for %s", event)
		}
	}
	start(pair)
	want("[] [] [codex]")
	path := filepath.Join(home, "paired", "default", "connection.json")
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("connection not private")
	}
	if _, err := PairedRuntime(ctx, pair); err == nil {
		t.Fatal("duplicate foreground instance")
	}
	edit := func(action string, yes bool) {
		t.Helper()
		data, err := PairedRuntime(ctx, PairOptions{Profile: "default", Action: action, ID: "codex", Yes: yes})
		encoded, _ := json.Marshal(data)
		if err != nil || data.(map[string]any)["saved"] != yes || strings.Contains(string(encoded), code) || strings.Contains(string(encoded), credential) {
			t.Fatalf("unsafe or missing %s result: %v", action, err)
		}
	}
	pathACP := program("codex-acp")
	want("[] [codex] []")
	edit("trust", false)
	state, err := readPairing(path)
	if err != nil || len(state.Grants) != 0 {
		t.Fatal("preview changed grants")
	}
	edit("trust", true)
	want("[codex] [codex] []")
	edit("revoke", true)
	want("[] [codex] []")
	if err := os.Remove(pathACP); err != nil {
		t.Fatal(err)
	}
	want("[] [] [codex]")
	edit("unpair", false)
	edit("unpair", true)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("unpair did not stop the foreground process")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("credential retained")
	}
	if _, err := os.Stat(filepath.Join(home, "paired", "default", "runtime-work")); err != nil {
		t.Fatal("working files removed")
	}
}

func TestPairingProfileValidation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LANGBOT_HOME", home)
	for _, name := range []string{"", "../bad", ".", "..", "a/b", "a\\b", "  ", "a b"} {
		if _, err := pairedDir(name); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	dir, err := pairedDir("desk")
	if err != nil {
		t.Fatal(err)
	}
	o := PairOptions{Action: "connect", Profile: "desk"}
	if _, err := PairedRuntime(t.Context(), o); err == nil {
		t.Fatal("connected without a profile")
	}
	if err = os.WriteFile(filepath.Join(dir, "connection.json"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PairedRuntime(t.Context(), o); err == nil || result.AsError(err).Kind != "precondition" {
		t.Fatal("ignored corrupt state")
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(dir, filepath.Join(home, "paired", "alias")); err != nil {
			t.Fatal(err)
		}
		if _, err := pairedDir("alias"); err == nil {
			t.Fatal("followed profile symlink")
		}
	}
}
