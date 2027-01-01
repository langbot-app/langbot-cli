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
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofrs/flock"
	"github.com/langbot-app/langbot-cli/internal/edge"
	"golang.org/x/net/websocket"
)

func TestDefaultRuntimeName(t *testing.T) {
	for host, want := range map[string]string{
		"":                 "Runtime",
		"bad\nlabel":       "Runtime",
		"  studio.local  ": "studio.local",
		"build-mac." + strings.Repeat("long.", 12) + "example": "build-mac",
		strings.Repeat("台", 65):                                strings.Repeat("台", 64),
	} {
		if got := defaultRuntimeName(host); got != want {
			t.Errorf("defaultRuntimeName(%q) = %q, want %q", host, got, want)
		}
	}
	_, err := SetupRuntime(t.Context(), PairOptions{Endpoint: "https://core.example"}, SetupOptions{Name: strings.Repeat("a", 65)})
	if err == nil || !strings.Contains(err.Error(), "64") {
		t.Fatalf("expected an explicit oversized name to be rejected, got %v", err)
	}
}

func TestSetupReconnectAndGrant(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("LANGBOT_HOME", home)
	t.Setenv("PATH", bin)
	for _, file := range []string{"codex", "kimi", "agy"} {
		if runtime.GOOS == "windows" {
			file += ".exe"
		}
		if err := os.WriteFile(filepath.Join(bin, file), []byte("not started"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	key := "lbd_" + strings.Repeat("k", 43)
	var count atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/runtimes/device/start", func(w http.ResponseWriter, r *http.Request) {
		var inv map[string]string
		if json.NewDecoder(r.Body).Decode(&inv) != nil || inv["name"] != "desk" || len(inv) != 1 {
			t.Errorf("inventory: %+v", inv)
		}
		count.Add(1)
		fmt.Fprintf(w, `{"code":0,"data":{"device_code":%q,"user_code":%q,"display_code":"FFFF-0000","verification_uri":"/home/runtimes/activate","interval":1,"expires_in":10}}`, strings.Repeat("d", 43), strings.Repeat("u", 32))
	})
	mux.HandleFunc("/api/v1/runtimes/device/poll", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"code":0,"data":{"status":"approved","runtime_id":"machine","workspace_id":"ws","credential":%q}}`, key)
	})
	mux.Handle("/api/v1/runtimes/ws", websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		_ = ws.SetDeadline(time.Now().Add(15 * time.Second))
		var hello struct{ Harnesses, Detected []string }
		if websocket.JSON.Receive(ws, &hello) != nil || !slices.Equal(hello.Harnesses, []string{"antigravity", "kimi"}) ||
			!slices.Contains(hello.Detected, "antigravity") || ws.Request().Header.Get("Authorization") != "Bearer "+key {
			t.Error("wrong approvals or account")
		}
		_ = websocket.JSON.Send(ws, map[string]any{"type": "runtime.ready", "version": 1})
		var text string
		_ = websocket.Message.Receive(ws, &text)
	}))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	o := PairOptions{Profile: "test", Endpoint: srv.URL, Version: "test"}
	prompts := 0
	setup := SetupOptions{Name: "desk", Foreground: true, NoBrowser: true, Prompt: func(string, string) { prompts++ }}
	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		var ready atomic.Bool
		o.Ready = func(string) { ready.Store(true); cancel() }
		_, err := SetupRuntime(ctx, o, setup)
		cancel()
		if err != nil || !ready.Load() {
			t.Fatalf("connect: %v", err)
		}
	}
	if prompts != 1 || count.Load() != 1 {
		t.Error("duplicate setup")
	}
	dir := filepath.Join(home, "paired", "test")
	if _, err := os.Stat(loginSettingsPath(dir)); !os.IsNotExist(err) {
		t.Error("foreground installed a service")
	}
	o.Endpoint = "https://different.example"
	if _, err := SetupRuntime(t.Context(), o, setup); err == nil {
		t.Fatal("redirected existing credential")
	}
}

func TestSetupLoginService(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd command fixture")
	}
	cfg, home, bin := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("LANGBOT_HOME", home)
	t.Setenv("PATH", bin)
	dir, err := pairedDir("test")
	if err != nil {
		t.Fatal(err)
	}
	record := loginRecord(dir)
	path, _ := nativeServicePath(record)
	s := loginUnit(record, "/bin/path with $HOME %i", "/data/$$/desk \"%i\"")
	if !strings.Contains(s, `ExecStart=/usr/bin/env -- "/bin/path with $$HOME %%i" _runtime-login "/data/$$$$/desk \"%%i\""`) || strings.Contains(s, "connection.json") {
		t.Fatal("bad login unit")
	}
	mac := record
	mac.ServiceManager = "launchd"
	if !strings.Contains(loginUnit(mac, "/A&B", dir), "/A&amp;B") {
		t.Error("unescaped launchd path")
	}
	log := filepath.Join(bin, "trace")
	t.Setenv("QA_TRACE", log)
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\necho \"$@\" >> \"$QA_TRACE\"\n[ \"$1\" = --user ] && [ \"$2\" != enable ]\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = startRuntimeLogin(t.Context(), dir); err == nil || err == errLoginCleanup {
		t.Fatal("expected a clean foreground fallback", err)
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "--user disable --now") {
		t.Fatal("did not clean failed registration", string(calls))
	}
	for _, p := range []string{path, loginSettingsPath(dir)} {
		if _, err = os.Stat(p); !os.IsNotExist(err) {
			t.Fatal("stale file", p)
		}
	}
	if err = os.WriteFile(path, []byte("other service"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = startRuntimeLogin(t.Context(), dir); err == nil {
		t.Fatal("overwrote another unit")
	}
	if err = removeRuntimeLogin(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "other service" {
		t.Fatal("removed another service")
	}
}

func TestSetupAutostartRegistrationAndUnpair(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd command fixture")
	}
	cfg, home, bin := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("LANGBOT_HOME", home)
	t.Setenv("PATH", bin)
	dir, err := pairedDir("qa")
	if err != nil {
		t.Fatal(err)
	}
	var s pairingState
	s.ID = "machine"
	s.Workspace = "ws"
	s.Credential = "lbd_" + strings.Repeat("k", 43)
	s.Endpoint = "https://core.example"
	s.Grants = map[string]nativeGrant{}
	if err = savePairing(filepath.Join(dir, "connection.json"), s); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\n[ \"$1\" = --user ]\n"), 0700); err != nil {
		t.Fatal(err)
	}
	held := flock.New(filepath.Join(dir, ".foreground.lock"))
	if ok, err := held.TryLock(); err != nil || !ok {
		t.Fatal(err)
	}
	defer held.Unlock()
	if err = startRuntimeLogin(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	path, err := nativeServicePath(loginRecord(dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, loginSettingsPath(dir)} {
		data, err := privateFile(file, 128<<10)
		if err != nil || strings.Contains(string(data), s.Credential) {
			t.Fatalf("unsafe registration %v", err)
		}
	}
	if _, err = SetupRuntime(t.Context(), PairOptions{Profile: "qa", Endpoint: s.Endpoint}, SetupOptions{Prompt: func(string, string) { t.Fatal("asked again") }}); err != nil {
		t.Fatal(err)
	}
	if _, err = PairedRuntime(t.Context(), PairOptions{Action: "unpair", Profile: "qa", Yes: true}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, loginSettingsPath(dir), filepath.Join(dir, "connection.json")} {
		if _, err = os.Stat(file); !os.IsNotExist(err) {
			t.Fatal("did not remove", file)
		}
	}
}

func TestSetupDiscoveryAndPersistentRevoke(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("LANGBOT_HOME", home)
	t.Setenv("PATH", bin)
	dir, err := pairedDir("auto")
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan []string, 12)
	mux := http.NewServeMux()
	mux.Handle("/api/v1/runtimes/ws", websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		_ = ws.SetDeadline(time.Now().Add(30 * time.Second))
		var hello struct{ Harnesses []string }
		if websocket.JSON.Receive(ws, &hello) != nil {
			t.Error("missing hello")
			return
		}
		_ = websocket.JSON.Send(ws, map[string]any{"type": "runtime.ready", "version": 1})
		events <- hello.Harnesses
		var text string
		_ = websocket.Message.Receive(ws, &text)
	}))
	host := httptest.NewServer(mux)
	defer host.Close()
	state := pairingState{Pairing: edge.Pairing{ID: "machine", Workspace: "ws", Credential: "lbd_" + strings.Repeat("k", 43)}, Endpoint: host.URL, Grants: map[string]nativeGrant{}, Auto: true}
	path := filepath.Join(dir, "connection.json")
	if err = savePairing(path, state); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := PairedRuntime(ctx, PairOptions{Action: "connect", Profile: "auto"}); done <- err }()
	want := func(ids ...string) {
		t.Helper()
		select {
		case got := <-events:
			if !slices.Equal(got, ids) {
				t.Fatalf("got %v, want %v", got, ids)
			}
		case err := <-done:
			t.Fatalf("early exit %v", err)
		case <-time.After(10 * time.Second):
			t.Fatalf("missing inventory %v", ids)
		}
	}
	change := func(action, id string) {
		t.Helper()
		if _, err = PairedRuntime(ctx, PairOptions{Action: action, Profile: "auto", ID: id, Yes: true}); err != nil {
			t.Fatal(err)
		}
	}
	install := func(name string) {
		t.Helper()
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err = os.WriteFile(filepath.Join(bin, name), []byte("never run"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	want()
	install("kimi")
	want("kimi")
	change("revoke", "kimi")
	want()
	if _, err = SetupRuntime(ctx, PairOptions{Endpoint: host.URL, Profile: "auto"}, SetupOptions{Foreground: true, Prompt: func(string, string) { t.Error("unexpected new approval") }}); err != nil {
		t.Fatal(err)
	}
	install("agy")
	want("antigravity")
	change("revoke", "antigravity")
	want()
	install("gemini")
	want("gemini")
	now, err := readPairing(path)
	if err != nil || !now.Auto || !now.Denied["kimi"] || now.Grants["kimi"].Executable != "" {
		t.Fatal("revoked program restored")
	}
	change("trust", "kimi")
	want("gemini", "kimi")
	change("trust", "antigravity")
	want("antigravity", "gemini", "kimi")
	cancel()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSetupAdapterRetryAndDeny(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("managed npm adapters are POSIX only")
	}
	dir, bin := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	program := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	program("node", "exit 1")
	program("npm", "exit 2")
	state := pairingState{Auto: true, Grants: map[string]nativeGrant{}, Denied: map[string]bool{"claude-code": true}}
	missing := []PairedProgram{{ID: "codex", MissingAdapter: true}, {ID: "claude-code", MissingAdapter: true}}
	q := newAdapterQueue(t.Context(), dir)
	defer q.stop()
	q.ensure(state, missing)
	wait := func(id string) {
		t.Helper()
		if q.attempts[id] == nil {
			t.Fatal("missing install attempt")
		}
		select {
		case <-q.attempts[id].done:
		case <-time.After(10 * time.Second):
			t.Fatal("install timed out")
		}
	}
	wait("codex")
	failed := q.attempts["codex"]
	if q.attempts["claude-code"] != nil || ManagedRuntimeAdapter(dir, "codex") != "" {
		t.Error("adapter deny or failure ignored")
	}
	q.ensure(state, missing)
	if failed != q.attempts["codex"] {
		t.Error("no retry cooldown")
	}
	program("npm", "mkdir -p node_modules/.bin\necho ok >node_modules/.bin/codex-acp\nchmod 700 node_modules/.bin/codex-acp")
	failed.next = time.Now().Add(-time.Second)
	q.ensure(state, missing)
	wait("codex")
	if ManagedRuntimeAdapter(dir, "codex") == "" {
		t.Fatal("did not recover")
	}
}

func TestSetupPinsAndExplicitProfiles(t *testing.T) {
	programs := []PairedProgram{{ID: "codex", Detected: "new", Digest: "digest", Approved: true}, {ID: "kimi", Detected: "new"}, {ID: "opencode", Detected: "new"}}
	state := pairingState{Grants: map[string]nativeGrant{"codex": {Executable: "original"}}, Denied: map[string]bool{"opencode": true}}
	if updateAutoGrants(&state, programs) {
		t.Fatal("changed explicit pairing")
	}
	state.Auto = true
	if !updateAutoGrants(&state, programs) || state.Grants["codex"].Executable != "original" || state.Grants["kimi"].Executable != "new" || len(state.Grants) != 2 {
		t.Error("incorrect local selection")
	}
}
