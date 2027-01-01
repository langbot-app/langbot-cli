package edge

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/langbot-app/langbot-cli/internal/harness"
	"golang.org/x/net/websocket"
)

// The provider list is available even when the local adapter isn't signed in.
// An invalid executable fixture also proves that failures stay local.
func TestOptionsRequireAnApprovedRuntime(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	bin := filepath.Join(home, "codex-acp")
	if err := os.WriteFile(bin, []byte("no local login"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("[model_providers.team]\nname='private label'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	spec := harness.Builtins()[0]
	hash, _ := harness.Digest(spec)
	p := Policy{Policy: harness.Policy{Root: root, AgentHome: home, Trusted: map[string]string{spec.ID: hash}, Executables: map[string]string{spec.Command: bin}}}
	id := strings.Repeat("a", 32)
	f := frame{Type: "runtime.options", RequestID: id, Harness: spec}
	rt := Runtime{Policy: p, ID: "desk", Key: "fixture", AllowStart: func(string) bool { return false }}
	if reply := rt.options(t.Context(), f); reply.Error != "unavailable" || len(reply.Options.Providers) > 0 {
		t.Fatal("revoked program still returned providers")
	}
	rt.AllowStart = nil
	altered := f
	altered.Harness.Args = []string{"extra"}
	if reply := rt.options(t.Context(), altered); len(reply.Options.Providers) > 0 {
		t.Fatal("unapproved command returned providers")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	server := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		defer cancel()
		_ = ws.SetDeadline(time.Now().Add(7 * time.Second))
		var hello map[string]any
		if err := websocket.JSON.Receive(ws, &hello); err != nil || hello["runtime_options"] != true {
			t.Error("missing option negotiation")
			return
		}
		if websocket.JSON.Send(ws, map[string]any{"type": "runtime.ready", "version": 1}) != nil || websocket.JSON.Send(ws, f) != nil {
			t.Error("setup failed")
			return
		}
		var buf string
		if err := websocket.Message.Receive(ws, &buf); err != nil {
			t.Error(err)
			return
		}
		var response optionsResult
		if err := json.Unmarshal([]byte(buf), &response); err != nil || response.RequestID != id || response.Type != "runtime.options.result" || response.Error != "unavailable" || !slices.Equal(response.Options.Providers, []string{"team"}) || strings.Contains(buf, home) || strings.Contains(buf, "private label") {
			t.Error("unexpected options response")
		}
	}))
	defer server.Close()
	rt.URL = server.URL
	_ = rt.Serve(ctx)
	if ctx.Err() != context.Canceled {
		t.Fatal("options handshake failed")
	}
	if items, err := os.ReadDir(root); err != nil || len(items) != 0 {
		t.Fatal("probe directory left behind")
	}
}
