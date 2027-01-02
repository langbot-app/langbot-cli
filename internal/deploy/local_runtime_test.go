package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func setupNativeRuntime(t *testing.T) (string, string) {
	t.Helper()
	dir, _ := nativeFixture(t)
	bin := t.TempDir()
	name := "opencode"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(bin, name)
	if err := os.WriteFile(path, []byte("must not execute"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return dir, path
}

func TestNativeRuntimeApproval(t *testing.T) {
	dir, path := setupNativeRuntime(t)
	call := func(action string, yes bool) string {
		t.Helper()
		v, err := LocalRuntime(t.Context(), dir, action, "opencode", yes)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(v)
		return string(data)
	}
	if s := call("local", false); strings.Contains(s, `"approved":true`) || !strings.Contains(s, `"detected":`) {
		t.Fatal(s)
	}
	if s := call("trust", false); !strings.Contains(s, `"saved":false`) {
		t.Fatal(s)
	}
	if _, err := os.Stat(filepath.Join(dir, localApprovals)); !os.IsNotExist(err) {
		t.Fatal("preview wrote approvals")
	}
	if r, err := nativeEdge(dir, 5300); err == nil || r != nil {
		t.Fatal("inventory requires the local credential")
	}
	if _, err := LocalRuntime(t.Context(), dir, "trust", "bogus", true); err == nil {
		t.Fatal("accepted unknown profile")
	}
	if _, err := LocalRuntime(t.Context(), dir, "trust", "kimi", true); err == nil {
		t.Fatal("missing executable")
	}
	call("trust", true)
	if _, err := nativeEdge(dir, 5300); err == nil {
		t.Fatal("missing credential")
	}
	if err := os.WriteFile(LocalKeyPath(dir), []byte("private-test-key"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "")
	if v := call("local", false); !strings.Contains(v, `"approved":true`) || strings.Contains(v, "private-test-key") {
		t.Fatal(v)
	}
	r, err := nativeEdge(dir, 15300)
	if err != nil || r == nil || r.ID != "local" || r.URL != "http://127.0.0.1:15300" || len(r.Policy.Trusted) != 1 {
		t.Fatal("incorrect native binding", err)
	}
	pinned, _ := filepath.EvalSymlinks(path)
	if r.Policy.Executables["opencode"] != pinned {
		t.Fatal("changed the executable")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if r, err := nativeEdge(dir, 15300); r == nil || err != nil || len(r.Policy.Trusted) != 0 || len(r.Detected) != 0 {
		t.Fatal("advertised missing program")
	}
	call("revoke", false)
	call("revoke", true)
	if r, err := nativeEdge(dir, 5300); err != nil || r == nil || len(r.Policy.Trusted) != 0 {
		t.Fatal("revoked approval was retained")
	}
	if _, err := LocalRuntime(t.Context(), dir, "revoke", "opencode", true); err == nil {
		t.Fatal("revoked twice")
	}
}

func TestNativeRuntimeInvalidState(t *testing.T) {
	dir, _ := setupNativeRuntime(t)
	if _, err := LocalRuntime(t.Context(), dir, "trust", "opencode", true); err != nil {
		t.Fatal(err)
	}
	reject := func() {
		t.Helper()
		if r, err := nativeEdge(dir, 5300); err == nil || r != nil {
			t.Fatal("invalid state registered")
		}
	}
	if err := os.WriteFile(LocalKeyPath(dir), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(LocalKeyPath(dir), 0644); err != nil {
			t.Fatal(err)
		}
		reject()
		if err := os.Chmod(LocalKeyPath(dir), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(dir, "runtime-work")); err != nil {
			t.Fatal(err)
		}
		reject()
	}
	if err := os.WriteFile(filepath.Join(dir, localApprovals), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	if _, err := LocalRuntime(t.Context(), dir, "trust", "opencode", true); err == nil {
		t.Fatal("replaced corrupt approvals")
	}
	if err := (Store{Dir: dir}).Write(t.Context(), Record{Driver: DriverDockerCompose}); err != nil {
		t.Fatal(err)
	}
	if _, err := LocalRuntime(t.Context(), dir, "local", "", false); err == nil {
		t.Fatal("accepted a Docker instance")
	}
}

func TestNativeRuntimeLifecycle(t *testing.T) {
	dir, _ := setupNativeRuntime(t)
	type connection struct {
		label  string
		closed <-chan struct{}
	}
	connected := make(chan connection, 10)
	server := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		closed := make(chan struct{})
		defer close(closed)
		var hello struct {
			ID        string `json:"runtime_id"`
			Detected  []string
			Version   string   `json:"lbctl_version"`
			Harnesses []string `json:"harnesses"`
		}
		if ws.Request().URL.Path != "/api/v1/runtimes/ws" || websocket.JSON.Receive(ws, &hello) != nil ||
			hello.ID != "local" || hello.Harnesses == nil || strings.Join(hello.Detected, ",") != "opencode" || hello.Version != "cli-test" {
			connected <- connection{label: "bad registration", closed: closed}
			return
		}
		if websocket.JSON.Send(ws, map[string]any{"type": "runtime.ready", "version": 1}) != nil {
			return
		}
		// Track each socket's close independently: on reconnect, the server handler for the
		// previous socket can observe EOF slightly after the next socket finishes registration.
		connected <- connection{
			label:  ws.Request().Header.Get("Authorization") + "/" + strings.Join(hello.Harnesses, ","),
			closed: closed,
		}
		var msg string
		_ = websocket.Message.Receive(ws, &msg)
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var log bytes.Buffer
	stopped := make(chan struct{})
	go func() { defer close(stopped); superviseLocal(ctx, dir, port, "cli-test", &log, 15*time.Millisecond) }()
	update := func(action string) {
		t.Helper()
		if _, err := LocalRuntime(ctx, dir, action, "opencode", true); err != nil {
			t.Fatal(err)
		}
	}
	wantConn := func(expected string) <-chan struct{} {
		t.Helper()
		select {
		case c := <-connected:
			if c.label != expected {
				t.Fatalf("expected %s got %s", expected, c.label)
			}
			return c.closed
		case <-time.After(6 * time.Second):
			t.Fatalf("timeout waiting for %s", expected)
			return nil
		}
	}
	wantClosed := func(closed <-chan struct{}) {
		t.Helper()
		select {
		case <-closed:
		case <-time.After(6 * time.Second):
			t.Fatal("timeout waiting for previous connection to close")
		}
	}
	key := func(s string) {
		t.Helper()
		if err := writeAtomic(LocalKeyPath(dir), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	key("test-key-one")
	prev := wantConn("Bearer test-key-one/")
	update("trust")
	wantClosed(prev)
	prev = wantConn("Bearer test-key-one/opencode")
	key("test-key-two")
	wantClosed(prev)
	prev = wantConn("Bearer test-key-two/opencode")
	update("revoke")
	wantClosed(prev)
	prev = wantConn("Bearer test-key-two/")
	update("trust")
	wantClosed(prev)
	prev = wantConn("Bearer test-key-two/opencode")
	cancel()
	wantClosed(prev)
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("supervisor leaked")
	}
	if strings.Contains(log.String(), "test-key") {
		t.Fatal("credential logged")
	}
}
