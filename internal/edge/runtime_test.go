package edge

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/langbot-app/langbot-cli/internal/harness"
	"github.com/langbot-app/langbot-cli/internal/result"
	"golang.org/x/net/websocket"
)

// Computed with Core's UTF-8, sorted-key sha256-tree-v1 encoder.
const skillDigest = "sha256:8aeb0d329e56b007f85f1d243a138acdb1cb67db6b43efc274789da3a200e8bf"

func sendFixtureSkill(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer run-fixture" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	fmt.Fprintf(w, `{"digest":%q,"files":[{"path":"工具/hello&.txt","executable":false,"content_base64":"b2s="}]}`, skillDigest)
}

func TestRunFileReplyUnconfirmed(t *testing.T) {
	for _, tc := range []struct {
		op, code string
		want     string
	}{
		{"reply.files", "file_delivery_unconfirmed", "result_unknown"},
		{"reply.files", "other_failure", "server"},
		{"output.commit", "file_delivery_unconfirmed", "server"},
	} {
		t.Run(tc.op+"-"+tc.code, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(http.StatusBadGateway)
				fmt.Fprintf(w, `{"error":%q,"detail":"private"}`, tc.code)
			}))
			defer server.Close()
			client, err := NewClient(server.URL, "fixture-run", "fixture-token", t.TempDir(), nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.Call(context.Background(), tc.op, map[string]any{"file_ids": []string{"file"}})
			failure := result.AsError(err)
			if calls != 1 || failure == nil || failure.Type != tc.want || failure.HTTPStatus != 502 || strings.Contains(failure.Message, "private") {
				t.Fatalf("unexpected delivery receipt: %d calls, %#v", calls, failure)
			}
			if tc.want == "result_unknown" && (failure.ServerCode != tc.code || result.ExitCode(err) != 7) {
				t.Fatalf("missing unconfirmed receipt: %#v", failure)
			}
		})
	}
}

func TestRunInstructionsReflectDestinations(t *testing.T) {
	for _, tc := range []struct {
		resources     string
		reply, commit bool
	}{
		{`{"output_reply":true}`, true, false},
		{`{"output_reply":false,"output_commit":true}`, false, true},
		{`{"output_reply":true,"output_commit":true}`, true, true},
		{`{"output_reply":false}`, false, false},
		{`{"output_reply":"yes","output_commit":true}`, false, false},
		{"", false, false},
	} {
		guide := runInstructions(json.RawMessage(tc.resources))
		for command, want := range map[string]bool{
			"tool describe":      true,
			"workspace describe": true,
			"result read":        true,
			"output upload":      tc.reply || tc.commit,
			"reply files":        tc.reply,
			"output commit":      tc.commit,
		} {
			if strings.Contains(guide, "lbctl run "+command) != want {
				t.Errorf("grants %q: want %s shown=%v", tc.resources, command, want)
			}
		}
	}
}

// Run the test executable as a local, explicitly approved line-v1 fixture.
func TestAgentFixture(t *testing.T) {
	if os.Getenv("LBCTL_RUN_ID") != "fixture-id" {
		return
	}
	prompt, err := io.ReadAll(os.Stdin)
	if err != nil || os.Getenv("LANGBOT_API_KEY") != "" || os.Getenv("LBCTL_RUN_TOKEN") != "run-fixture" || !strings.Contains(string(prompt), "fixture question") {
		os.Exit(3)
	}
	guide, err := os.ReadFile(os.Getenv("LBCTL_RUN_SKILL"))
	if err != nil || !bytes.Contains(guide, []byte("lbctl run output commit")) || bytes.Contains(guide, []byte("lbctl run reply files")) {
		os.Exit(4)
	}
	client, err := NewClient(os.Getenv("LBCTL_RUN_URL"), "fixture-id", "run-fixture", os.Getenv("LBCTL_RUN_DIR"), nil)
	if err != nil {
		os.Exit(7)
	}
	inbox := filepath.Dir(os.Getenv("LBCTL_RUN_SKILL"))
	file := filepath.Join(inbox, "01-input.txt")
	if strings.Contains(string(prompt), "select first input") {
		dest := filepath.Join(filepath.Base(inbox), "01-input")
		encoded, _ := json.Marshal(dest)
		if _, err := os.Stat(file); !os.IsNotExist(err) || !bytes.Contains(prompt, encoded) || !bytes.Contains(prompt, []byte("lbctl run input read")) || !bytes.Contains(prompt, []byte("att-2")) {
			os.Exit(5)
		}
		if n, err := client.Download(context.Background(), "att-1", dest, maxInput); err != nil || n != 4 {
			os.Exit(9)
		}
		file = filepath.Join(os.Getenv("LBCTL_RUN_DIR"), dest)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "data" {
		os.Exit(6)
	}
	if _, err := client.Skill(context.Background(), "demo", os.Getenv("LBCTL_RUN_SKILL")); err != nil {
		os.Exit(8)
	}
	if strings.Contains(string(prompt), "fail before output") {
		os.Exit(42)
	}
	fmt.Println("answer")
	if strings.Contains(string(prompt), "wait for cancel") {
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func TestRuntimeDirectControlAndRunData(t *testing.T) {
	t.Setenv("LANGBOT_API_KEY", "admin-fixture")
	for _, mode := range []string{"complete", "on-demand", "unknown-mode", "cancel", "expired", "untrusted", "nonzero", "refresh"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			bin, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			spec := harness.Spec{ID: "fixture", Protocol: "line-v1", Command: "fixture", Args: []string{"-test.run=^TestAgentFixture$"}}
			hash, err := harness.Digest(spec)
			if err != nil {
				t.Fatal(err)
			}
			p := Policy{Policy: harness.Policy{Root: dir, Executables: map[string]string{"fixture": bin}, Trusted: map[string]string{"fixture": hash}}}
			result := make(chan string, 1)
			reload := make(chan struct{})
			mux := http.NewServeMux()
			mux.HandleFunc(gateway+"/runs/fixture-id/skill.read", sendFixtureSkill)
			mux.HandleFunc(gateway+"/runs/fixture-id/input.read", func(w http.ResponseWriter, r *http.Request) {
				var body struct{ Ref string }
				if mode == "expired" || mode == "untrusted" || mode == "unknown-mode" || r.Header.Get("Authorization") != "Bearer run-fixture" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Ref != "att-1" {
					t.Error("attachment request without authorization")
				}
				if mode == "refresh" {
					close(reload)
				}
				w.Header().Set("X-File-Size", "4")
				fmt.Fprint(w, "data")
			})
			mux.Handle(gateway+"/ws", websocket.Handler(func(ws *websocket.Conn) {
				_ = ws.SetDeadline(time.Now().Add(10 * time.Second))
				if ws.Request().Header.Get("Authorization") != "Bearer runtime-fixture" || ws.Request().Header.Get("X-Workspace-Id") != "workspace" {
					t.Error("wrong WS authorization")
				}
				var hello map[string]any
				if websocket.JSON.Receive(ws, &hello) != nil || hello["runtime_id"] != "desk" || hello["type"] != "runtime.hello" || fmt.Sprint(hello["harnesses"]) != "[fixture]" ||
					hello["runtime_options"] != true || hello["runtime_probe"] != true || fmt.Sprint(hello["capabilities"]) != "[input_on_demand]" {
					t.Error("bad hello")
					return
				}
				_ = websocket.JSON.Send(ws, map[string]any{"type": "runtime.ready", "version": 1})
				expiry := time.Now().Add(time.Minute).Unix()
				prompt := "fixture question"
				inputs := []any{map[string]any{"ref": "att-1", "name": "../input.txt"}}
				inputMode := ""
				switch mode {
				case "on-demand":
					inputMode = mode
					prompt += " select first input"
					inputs = append(inputs, map[string]any{"ref": "att-2", "name": "other.txt"})
				case "unknown-mode":
					inputMode = mode
				case "expired":
					expiry = 1
				case "untrusted":
					spec.Args = append(spec.Args, "changed")
				case "nonzero":
					prompt += " fail before output"
				case "cancel":
					prompt += " wait for cancel"
				}
				_ = websocket.JSON.Send(ws, map[string]any{
					"type": "run.start", "workspace_id": "workspace", "run_id": "fixture-id", "session_id": "session",
					"harness": spec, "run_token": "run-fixture", "expires_at": expiry, "prompt": prompt,
					"attachments": inputs, "input_mode": inputMode,
					"resources": map[string]bool{"output_commit": true, "output_reply": false},
				})
				var events []string
				for {
					var msg struct {
						Type  string
						Event struct {
							Type string
							Data map[string]string
						}
					}
					if err := websocket.JSON.Receive(ws, &msg); err != nil {
						result <- "receive failed"
						return
					}
					if msg.Type != "run.event" {
						result <- strings.Join(append(events, msg.Type), " ")
						return
					}
					events = append(events, msg.Event.Type)
					if msg.Event.Data["content"] != "answer\n" {
						t.Errorf("bad content: %v", msg.Event)
					}
					if mode == "cancel" && msg.Event.Type == "message.delta" {
						_ = websocket.JSON.Send(ws, map[string]string{"type": "run.cancel", "run_id": "fixture-id"})
					}
				}
			}))
			srv := httptest.NewServer(mux)
			defer srv.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			err = (Runtime{URL: srv.URL, ID: "desk", Workspace: "workspace", Key: "runtime-fixture", Policy: p, Once: mode != "refresh", ReloadWhenIdle: reload}).Serve(ctx)
			if (err == nil) != (mode == "complete" || mode == "on-demand" || mode == "refresh") || ctx.Err() != nil {
				t.Fatalf("unexpected result %v", err)
			}
			want := "run.failed"
			switch mode {
			case "complete", "on-demand", "refresh":
				want = "message.delta message.completed run.completed"
			case "cancel":
				want = "message.delta run.cancelled"
			}
			select {
			case got := <-result:
				if got != want {
					t.Errorf("received %q, want %q", got, want)
				}
			case <-ctx.Done():
				t.Fatal("no result")
			}
			if paths, _ := filepath.Glob(filepath.Join(dir, "*", ".lbctl-skill-*")); len(paths) != 0 {
				t.Fatal("Skill leaked into the next session turn")
			}
			if paths, _ := filepath.Glob(filepath.Join(dir, "*", ".lbctl-inbox-*")); len(paths) != 0 {
				t.Fatalf("inboxes left behind: %v", paths)
			}
		})
	}
}

func TestLocalTrustRequiresConfirmation(t *testing.T) {
	dir := t.TempDir()
	bin, _ := os.Executable()
	path := filepath.Join(dir, "policy.json")
	body, _ := json.Marshal(Policy{Policy: harness.Policy{Root: dir, Executables: map[string]string{"opencode": bin}}})
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	for _, yes := range []bool{false, true} {
		if _, err := Trust(path, "opencode", "", yes); err != nil {
			t.Fatal(err)
		}
		p, err := LoadPolicy(path)
		if err != nil || len(p.ids()) != map[bool]int{true: 1, false: 0}[yes] {
			t.Fatalf("yes=%v policy error %v", yes, err)
		}
	}
}

func TestSkillTreeAndPermission(t *testing.T) {
	const digest = skillDigest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer run-fixture" {
			t.Error("wrong auth")
		}
		switch r.URL.Path {
		case gateway + "/runs/one/skill.read":
			sendFixtureSkill(w, r)
		case gateway + "/runs/one/interaction.request":
			var payload map[string]any
			if json.NewDecoder(r.Body).Decode(&payload) != nil || payload["question"] != "read?" {
				t.Error("invalid interaction")
			}
			fmt.Fprint(w, `{"option_id":"yes"}`)
		default:
			t.Error("unknown request")
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	c, err := NewClient(srv.URL, "one", "run-fixture", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	options := map[string]any{"toolCall": map[string]any{"title": "read?"}, "options": []any{map[string]any{"optionId": "yes", "name": "Allow"}}}
	if answer, err := c.permission(t.Context(), options); err != nil || answer != "yes" {
		t.Fatalf("approval: %s %v", answer, err)
	}
	inbox, err := os.MkdirTemp(dir, ".lbctl-inbox-")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	defer removeTree(parent, filepath.Base(inbox))
	guide := filepath.Join(inbox, "SKILL.md")
	for range 2 {
		if _, err := c.Skill(t.Context(), "demo", guide); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(inbox, ".lbctl-skill-"+strings.TrimPrefix(digest, "sha256:"), "工具", "hello&.txt")
	if info, err := os.Stat(target); err != nil || info.Mode().Perm()&0222 != 0 {
		t.Fatalf("expected a read-only Skill, got %v %v", info, err)
	}
	if err := os.Chmod(target, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("no"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Skill(t.Context(), "demo", guide); err == nil {
		t.Fatal("reused a changed cache entry")
	}
}

func TestDownloadBoundAssetInOneRequest(t *testing.T) {
	payload := strings.Repeat("a", maxFile)
	count := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count++
		var request struct {
			Ref            string
			Offset, Length int
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Ref != "opaque" || request.Offset != 0 || request.Length != 0 {
			t.Errorf("unexpected request: %+v", request)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("X-File-Size", fmt.Sprint(len(payload)))
		_, _ = io.WriteString(w, payload)
	}))
	dir := t.TempDir()
	c, err := NewClient(srv.URL, "run-1", "fixture", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := c.Download(t.Context(), "opaque", "artifact.bin", maxInput)
	srv.Close()
	if n != maxFile || err != nil || count != 1 {
		t.Fatalf("size=%d err=%v requests=%d", n, err, count)
	}
	file, err := os.ReadFile(filepath.Join(dir, "artifact.bin"))
	if err != nil || string(file) != payload {
		t.Fatal("changed attachment bytes")
	}
}

func TestIncompleteDownloadRemovesPartial(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-File-Size", "9")
		fmt.Fprint(w, "short")
	}))
	defer srv.Close()
	dir := t.TempDir()
	c, err := NewClient(srv.URL, "one", "fixture", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Download(t.Context(), "att-1", "partial", maxInput); err == nil {
		t.Fatal("accepted incomplete attachment")
	}
	if _, err := os.Stat(filepath.Join(dir, "partial")); !os.IsNotExist(err) {
		t.Fatal("left partial file")
	}
}

func TestTrustSignedSpecDoesNotGrantUnsignedCopy(t *testing.T) {
	dir := t.TempDir()
	bin, _ := os.Executable()
	key, secret, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "policy.json")
	specPath := filepath.Join(dir, "sample.json")
	spec := harness.Spec{ID: "sample", Command: "sample-acp", Protocol: "acp-v1", Args: []string{"--stdio"}}
	digest, err := harness.Digest(spec)
	if err != nil {
		t.Fatal(err)
	}
	write := func(path string, v any) {
		body, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, Policy{Policy: harness.Policy{Root: dir, Executables: map[string]string{spec.Command: bin}, Trusted: map[string]string{spec.ID: digest}, PublicKeys: map[string]string{"release": base64.StdEncoding.EncodeToString(key)}}})
	canonical, _ := harness.Canonical(spec)
	spec.Signature = &harness.Signature{KeyID: "release", Value: base64.StdEncoding.EncodeToString(ed25519.Sign(secret, canonical))}
	write(specPath, spec)
	if _, err := Trust(path, spec.ID, specPath, false); err != nil {
		t.Fatal(err)
	}
	p, _ := LoadPolicy(path)
	if p.Trusted[spec.ID] != digest {
		t.Fatal("preview mutated policy")
	}
	if _, err := Trust(path, spec.ID, specPath, true); err != nil {
		t.Fatal(err)
	}
	p, err = LoadPolicy(path)
	if err != nil || len(p.ids()) != 1 || p.ids()[0] != spec.ID || harness.Validate(p.Policy, spec, dir) != nil {
		t.Fatal("signed declaration not available")
	}
	spec.Args = []string{"--changed"}
	write(specPath, spec)
	if _, err := Trust(path, spec.ID, specPath, true); err == nil {
		t.Fatal("accepted modified signed spec")
	}
	spec.Args = []string{"--stdio"}
	spec.Signature = nil
	p, _ = LoadPolicy(path)
	if harness.Validate(p.Policy, spec, dir) == nil {
		t.Fatal("accepted unsigned copy after signed authorization")
	}
}

func TestRuntimeNamesMatchTheCoreRegistrationLimit(t *testing.T) {
	tooLong := strings.Repeat("a", 64)
	for _, pair := range [][2]string{{tooLong, "codex"}, {"desk", tooLong}} {
		runtime := Runtime{URL: "https://core.invalid", ID: pair[0], Key: "test", Policy: Policy{Harnesses: []string{pair[1]}}, Once: true}
		if err := runtime.Serve(t.Context()); err == nil || result.AsError(err).Kind != "input" {
			t.Fatalf("expected rejection before connecting for %v, got %v", pair, err)
		}
	}
}

func TestSessionQueueOrderAndCancellation(t *testing.T) {
	q := make(sessionQueues)
	turn := func(key string) activeRun { return activeRun{session: key, ready: q.enqueue(key)} }
	check := func(run activeRun, want bool) {
		t.Helper()
		select {
		case <-run.ready:
			if !want {
				t.Fatal("overlapping turns in one session")
			}
		default:
			if want {
				t.Fatal("ready turn was blocked")
			}
		}
	}
	first, cancelled, next, last := turn("a"), turn("a"), turn("a"), turn("a")
	other := turn("b")
	check(first, true)
	check(other, true)
	check(cancelled, false)
	q.finish(cancelled)
	q.finish(other)
	check(next, false)
	q.finish(first)
	check(next, true)
	check(last, false)
	q.finish(next)
	check(last, true)
	q.finish(last)
	if len(q) != 0 {
		t.Fatal("retained idle session")
	}
}

func TestRuntimeAnswersCoreProbe(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	server := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		_ = ws.SetDeadline(time.Now().Add(5 * time.Second))
		var hello map[string]any
		if websocket.JSON.Receive(ws, &hello) != nil || hello["runtime_probe"] != true || hello["version"] != float64(1) {
			t.Error("missing runtime probe negotiation")
			return
		}
		_ = websocket.JSON.Send(ws, map[string]any{"type": "runtime.ready", "version": 1})
		for _, challenge := range []string{"", strings.ToUpper(id), id + "0", id} {
			if err := websocket.JSON.Send(ws, map[string]string{"type": "runtime.ping", "request_id": challenge}); err != nil {
				t.Error(err)
				return
			}
		}
		var reply map[string]string
		if err := websocket.JSON.Receive(ws, &reply); err != nil || len(reply) != 2 || reply["type"] != "runtime.pong" || reply["request_id"] != id {
			t.Errorf("unexpected probe reply: %v, %v", reply, err)
		}
		_ = websocket.JSON.Send(ws, map[string]string{"type": "runtime.revoked"})
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	rt := Runtime{URL: server.URL, ID: "local", Key: "fixture", Detected: []string{}, Once: true}
	if err := rt.Serve(ctx); err == nil || result.AsError(err).Kind != "auth" {
		t.Fatalf("expected revocation after probe, got %v", err)
	}
}
