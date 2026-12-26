package harness

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, mode string) Config {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	spec := Spec{ID: "sample", Command: "test-acp", Protocol: "acp-v1", Args: []string{"-test.run=^TestHarnessChild$"}}
	hash, err := Digest(spec)
	if err != nil {
		t.Fatal(err)
	}
	return Config{Spec: spec, Dir: root, Prompt: "ask", SessionKey: "gateway/tenant/agent/conversation",
		Policy: Policy{Root: root, Executables: map[string]string{"test-acp": exe}, Trusted: map[string]string{"sample": hash}, SessionDir: t.TempDir()},
		Env:    map[string]string{"LBCTL_RUN_ID": mode, "LBCTL_RUN_DIR": root, "LBCTL_RUN_TOKEN": "run-test-value", "LANGBOT_API_KEY": "denied"},
		Emit:   func(string, map[string]any) error { return nil },
	}
}

func TestSignatureAndLocalAuthorization(t *testing.T) {
	cfg := fixture(t, "probe")
	builtins := Builtins()
	orig, err := Canonical(builtins[2])
	if err != nil || string(orig) != `{"id":"opencode","protocol":"acp-v1","command":"opencode","args":["acp"]}` {
		t.Fatalf("canonical form %s, %v", orig, err)
	}
	if err := Validate(cfg.Policy, cfg.Spec, cfg.Dir); err != nil {
		t.Fatal(err)
	}
	tampered := cfg.Spec
	tampered.Args = []string{"other"}
	if err := Validate(cfg.Policy, tampered, cfg.Dir); err == nil {
		t.Fatal("accepted modified arguments")
	}
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	body, err := Canonical(cfg.Spec)
	if err != nil {
		t.Fatal(err)
	}
	sig := Signature{"local", base64.StdEncoding.EncodeToString(ed25519.Sign(private, body))}
	cfg.Spec.Signature = &sig
	if err := Validate(cfg.Policy, cfg.Spec, cfg.Dir); err == nil {
		t.Fatal("unknown signer was treated as an unsigned approval")
	}
	cfg.Policy.PublicKeys = map[string]string{"local": base64.StdEncoding.EncodeToString(pub)}
	cfg.Policy.Trusted = nil
	if err := Validate(cfg.Policy, cfg.Spec, cfg.Dir); err != nil {
		t.Fatal(err)
	}
	cfg.Spec.Command = "other"
	cfg.Policy.Executables["other"] = cfg.Policy.Executables["test-acp"]
	if err := Validate(cfg.Policy, cfg.Spec, cfg.Dir); err == nil {
		t.Fatal("changed command accepted")
	}
	cfg.Spec.Command = "test-acp"
	sig.Value = "invalid"
	if err := Validate(cfg.Policy, cfg.Spec, cfg.Dir); err == nil {
		t.Fatal("invalid signature accepted")
	}
}

func TestCommandAndDirectoryMustBeLocal(t *testing.T) {
	cfg := fixture(t, "probe")
	for _, name := range []string{"", "sh", "powershell.exe", "shell.cmd", "python /x", "../binary", "/bin/name"} {
		candidate := cfg.Spec
		candidate.Command = name
		if _, err := Digest(candidate); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	outside := t.TempDir()
	if Validate(cfg.Policy, cfg.Spec, outside) == nil {
		t.Fatal("outside root accepted")
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(cfg.Dir, "linked")
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		if Validate(cfg.Policy, cfg.Spec, link) == nil {
			t.Fatal("outside link accepted")
		}
	}
	cfg.Policy.Executables["test-acp"] = "test-acp"
	if Validate(cfg.Policy, cfg.Spec, cfg.Dir) == nil {
		t.Fatal("PATH command accepted")
	}
	cfg.Policy.Executables["test-acp"] = "/bin/sh"
	if Validate(cfg.Policy, cfg.Spec, cfg.Dir) == nil {
		t.Fatal("shell accepted")
	}
}

func TestRejectNetworkStdioAndMalformedMCP(t *testing.T) {
	cfg := fixture(t, "probe")
	for _, server := range []map[string]any{
		{"name": "n", "type": "stdio", "command": "test-acp"},
		{"name": "n", "type": "http", "url": "file:///tmp/file"},
		{"name": "n", "type": "http", "url": "http://example.test", "headers": map[string]any{"A": "bad\nvalue"}},
		{"name": "n", "type": "sse", "url": "https://example.test", "command": "example"},
	} {
		cfg.MCPServers = []map[string]any{server}
		if _, err := cfg.servers(); err == nil {
			t.Fatal("invalid server accepted")
		}
	}
}

func withDeadline(t *testing.T) context.Context {
	t.Helper()
	ctx, done := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(done)
	return ctx
}

func TestStreamingSteeringPermissionAndResume(t *testing.T) {
	t.Setenv("LANGBOT_API_KEY", "denied")
	t.Setenv("LBCTL_RUNTIME_TOKEN", "denied")
	cfg := fixture(t, "resume")
	cfg.Policy.LocalMCP = []map[string]any{{"name": "local", "type": "stdio", "command": "approved-mcp"}}
	cfg.MCPServers = []map[string]any{{"name": "business", "type": "http", "url": "https://example.test", "headers": map[string]any{"X-A": "a"}}}
	steer := make(chan Steer, 1)
	steer <- Steer{Text: "next", DeliveryID: "second"}
	cfg.Steer = steer
	events := []string{}
	cfg.Emit = func(kind string, data map[string]any) error {
		if kind == "message.delta" {
			events = append(events, data["content"].(string))
		} else {
			events = append(events, kind)
		}
		return nil
	}
	requests := 0
	cfg.Permission = func(ctx context.Context, params map[string]any) (string, error) {
		requests++
		return "yes", nil
	}
	for i := 0; i < 2; i++ {
		if err := Run(withDeadline(t), cfg); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"tool_call.started", "tool_call.updated", "session/new:ask:yes",
		"tool_call.started", "tool_call.updated", "session/new:next:yes", "run.steer.ack",
		"tool_call.started", "tool_call.updated", "session/load:ask:yes",
	}
	if !slices.Equal(events, want) || requests != 3 {
		t.Fatalf("events %q, permissions %d", events, requests)
	}
}

func TestNoDefaultGrantAndNoErrorReplay(t *testing.T) {
	for _, mode := range []string{"denied", "unknown", "bad-frame", "agent-error"} {
		t.Run(mode, func(t *testing.T) {
			cfg := fixture(t, mode)
			var text string
			if mode == "unknown" {
				cfg.Permission = func(context.Context, map[string]any) (string, error) { return "unoffered", nil }
			}
			cfg.Emit = func(kind string, data map[string]any) error {
				if kind == "message.delta" {
					text += data["content"].(string)
				}
				return nil
			}
			err := Run(withDeadline(t), cfg)
			if mode == "denied" {
				if err != nil || text != "session/new:ask:cancelled" {
					t.Fatalf("permission fallback %q %v", text, err)
				}
			} else if err == nil || strings.Contains(err.Error(), cfg.Env["LBCTL_RUN_TOKEN"]) {
				t.Fatal("must fail without leaking the run token")
			}
		})
	}
}

func TestSessionLockAndCancellation(t *testing.T) {
	cfg := fixture(t, "cancel")
	ctx, cancel := context.WithCancel(withDeadline(t))
	defer cancel()
	cfg.Permission = func(_ context.Context, _ map[string]any) (string, error) {
		if err := Run(ctx, cfg); err == nil || !strings.Contains(err.Error(), "busy") {
			t.Fatalf("overlapping run %v", err)
		}
		cancel()
		return "", ctx.Err()
	}
	if err := Run(ctx, cfg); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(cfg.Dir, "cancelled")); err != nil || string(b) != "s1" {
		t.Fatalf("missing cancellation: %q %v", b, err)
	}
}

func TestMinimalLineHarness(t *testing.T) {
	cfg := fixture(t, "line")
	cfg.Spec.Protocol = "line-v1"
	cfg.Policy.Trusted[cfg.Spec.ID], _ = Digest(cfg.Spec)
	var text string
	cfg.Emit = func(kind string, data map[string]any) error { text += data["content"].(string); return nil }
	if err := Run(withDeadline(t), cfg); err != nil {
		t.Fatal(err)
	}
	if text != "ask\n[redacted]\n" {
		t.Fatalf("unexpected output %q", text)
	}
}

// This test binary is also the fake ACP agent. All messages cross real pipes.
func TestHarnessChild(t *testing.T) {
	mode := os.Getenv("LBCTL_RUN_ID")
	if os.Getenv("LBCTL_RUN_TOKEN") != "run-test-value" {
		return
	}
	if os.Getenv("LBCTL_RUNTIME_TOKEN") != "" || os.Getenv("LANGBOT_API_KEY") != "" || os.Getenv("LBCTL_BIN") == "" || os.Getenv("HOME") == "" {
		os.Exit(3)
	}
	if mode == "line" {
		input, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		fmt.Print(input)
		fmt.Println(os.Getenv("LBCTL_RUN_TOKEN"))
		os.Exit(0)
	}
	if mode == "bad-frame" {
		fmt.Println("bad json")
		os.Exit(1)
	}
	var promptID any
	var method, text string
	enc := json.NewEncoder(os.Stdout)
	send := func(data map[string]any) {
		data["jsonrpc"] = "2.0"
		if enc.Encode(data) != nil {
			os.Exit(4)
		}
	}
	update := func(body map[string]any) {
		send(map[string]any{"method": "session/update", "params": map[string]any{"sessionId": "s1", "update": body}})
	}
	chunk := func(s string) {
		update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": s}})
	}
	dec := json.NewDecoder(os.Stdin)
	for {
		var msg map[string]any
		if dec.Decode(&msg) != nil {
			switch mode {
			case "flush":
				// Some real clients persist their turn only after stdin closes.
				_ = os.Stdout.Close()
				time.Sleep(40 * time.Millisecond)
				if os.WriteFile("saved-turn", []byte(text), 0600) != nil {
					os.Exit(9)
				}
			case "hang":
				time.Sleep(time.Minute)
			}
			os.Exit(0)
		}
		params, _ := msg["params"].(map[string]any)
		switch msg["method"] {
		case "initialize":
			if mode == "agent-error" {
				send(map[string]any{"id": msg["id"], "error": map[string]any{"message": os.Getenv("LBCTL_RUN_TOKEN")}})
				continue
			}
			send(map[string]any{"id": msg["id"], "result": map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true}}})
		case "session/new", "session/load":
			method = msg["method"].(string)
			if mode == "resume" {
				list := params["mcpServers"].([]any)
				if len(list) != 2 || len(list[0].(map[string]any)["env"].([]any)) != 0 || len(list[1].(map[string]any)["headers"].([]any)) != 1 {
					os.Exit(5)
				}
			}
			if method == "session/load" {
				if params["sessionId"] != "s1" {
					os.Exit(6)
				}
				chunk("historical output")
			}
			send(map[string]any{"id": msg["id"], "result": map[string]any{"sessionId": "s1"}})
		case "session/prompt":
			promptID = msg["id"]
			text = params["prompt"].([]any)[0].(map[string]any)["text"].(string)
			update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1"})
			update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1"})
			send(map[string]any{"method": "session/request_permission", "id": "p1", "params": map[string]any{"sessionId": "s1", "options": []any{
				map[string]any{"optionId": "yes", "kind": "allow_once", "name": "Allow"},
				map[string]any{"optionId": "no", "kind": "reject_once", "name": "Deny"},
			}}})
		case "session/cancel":
			if params["sessionId"] == "s1" {
				_ = os.WriteFile("cancelled", []byte("s1"), 0600)
			}
			os.Exit(0)
		case nil:
			if msg["id"] != "p1" {
				os.Exit(7)
			}
			outcome := msg["result"].(map[string]any)["outcome"].(map[string]any)
			decision := outcome["outcome"].(string)
			if decision == "selected" {
				decision = outcome["optionId"].(string)
			}
			if mode == "split" {
				chunk("answer:run-test-")
				chunk("value")
			} else {
				chunk(method + ":" + text + ":" + decision)
			}
			send(map[string]any{"id": promptID, "result": map[string]any{"stopReason": "end_turn"}})
		default:
			os.Exit(8)
		}
	}
}

func TestACPFlushBeforeReaping(t *testing.T) {
	cfg := fixture(t, "flush")
	for _, prompt := range []string{"first", "next"} {
		cfg.Prompt = prompt
		if err := Run(withDeadline(t), cfg); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(cfg.Dir, "saved-turn"))
		if err != nil || string(data) != prompt {
			t.Fatalf("agent did not persist %q on EOF: %q, %v", prompt, data, err)
		}
	}
}

func TestACPShutdownBoundedAfterEndTurn(t *testing.T) {
	cfg := fixture(t, "hang")
	// The child ignores EOF. A completed prompt should still succeed before
	// the caller's longer deadline, with no lingering process or second Wait.
	if err := Run(withDeadline(t), cfg); err != nil {
		t.Fatal(err)
	}
}

func TestACPShutdownLeavesTimeForDelivery(t *testing.T) {
	cfg := fixture(t, "hang")
	ctx, cancel := context.WithTimeout(t.Context(), 1800*time.Millisecond)
	defer cancel()
	if err := Run(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("shutdown consumed the run deadline")
	}
}

func TestSplitToken(t *testing.T) {
	cfg := fixture(t, "split")
	var text string
	cfg.Emit = func(kind string, data map[string]any) error {
		if kind == "message.delta" {
			text += data["content"].(string)
		}
		return nil
	}
	if err := Run(withDeadline(t), cfg); err != nil {
		t.Fatal(err)
	}
	if text != "answer:[redacted]" {
		t.Fatal("stream did not redact split token")
	}
}

func TestInteractionErrorsCancelOnlyPermission(t *testing.T) {
	for _, failure := range []error{errors.New("interactions unavailable"), context.DeadlineExceeded, errors.New("refused")} {
		t.Run(failure.Error(), func(t *testing.T) {
			cfg := fixture(t, "interaction")
			cfg.Permission = func(context.Context, map[string]any) (string, error) { return "yes", failure }
			var text string
			cfg.Emit = func(kind string, data map[string]any) error {
				if kind == "message.delta" {
					text += data["content"].(string)
				}
				return nil
			}
			if err := Run(withDeadline(t), cfg); err != nil || text != "session/new:ask:cancelled" {
				t.Fatalf("decision %q err=%v", text, err)
			}
		})
	}
}

func TestExplicitRejectionCancelsPermission(t *testing.T) {
	cfg := fixture(t, "rejection")
	cfg.Permission = func(context.Context, map[string]any) (string, error) { return "no", nil }
	var text string
	cfg.Emit = func(kind string, data map[string]any) error {
		if kind == "message.delta" {
			text += data["content"].(string)
		}
		return nil
	}
	if err := Run(withDeadline(t), cfg); err != nil || text != "session/new:ask:cancelled" {
		t.Fatalf("rejection outcome %q err=%v", text, err)
	}
}

func TestChildInheritsPublicCAPathsOnly(t *testing.T) {
	cfg := fixture(t, "stream")
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	t.Setenv("SSL_CERT_FILE", ca)
	t.Setenv("SSL_CERT_DIR", dir)
	t.Setenv("LBCTL_API_KEY", "management-fixture")
	t.Setenv("SSL_CLIENT_KEY", "private-fixture")
	env, err := cfg.environment(t.TempDir(), cfg.Policy.Executables[cfg.Spec.Command])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(env, "SSL_CERT_FILE="+ca) || !slices.Contains(env, "SSL_CERT_DIR="+dir) {
		t.Fatal("missing private CA trust")
	}
	for _, value := range env {
		if strings.HasPrefix(value, "LBCTL_API_KEY=") || strings.HasPrefix(value, "SSL_CLIENT_KEY=") {
			t.Fatal("leaked private credentials")
		}
	}
}
