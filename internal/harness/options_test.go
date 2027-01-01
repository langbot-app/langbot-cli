package harness

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func optionsFixture(t *testing.T) Config {
	t.Helper()
	cfg := fixture(t, "options")
	cfg.Spec.ID = "opencode"
	cfg.Spec.Args = []string{"-test.run=^TestOptionsChild$"}
	hash, err := Digest(cfg.Spec)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Policy.Trusted = map[string]string{cfg.Spec.ID: hash}
	return cfg
}

func TestDiscoverAndApplyOptions(t *testing.T) {
	cfg := optionsFixture(t)
	cfg.Policy.LocalMCP = []map[string]any{{"name": "internal", "type": "stdio", "command": "local"}}
	cfg.MCPServers = []map[string]any{{"name": "external", "type": "http", "url": "https://example.test"}}
	ctx := withDeadline(t)
	cfg.Selection = Selection{Provider: "lab", Model: "lab/deep"}
	opts, err := Discover(ctx, cfg)
	if err != nil || opts.CurrentModel != "lab/deep" || opts.CurrentEffort != "low" || !slices.Equal(opts.Providers, []string{"office", "lab"}) ||
		len(opts.Models) != 2 || opts.Models[1].ID != "lab/deep" || opts.Models[1].Provider != "lab" ||
		len(opts.Models[0].Efforts) != 0 || !slices.Equal(opts.Efforts, []string{"low", "high"}) ||
		!slices.Equal(opts.Models[1].Efforts, opts.Efforts) {
		t.Fatalf("catalog %#v, err=%v", opts, err)
	}
	checkpoints, err := os.ReadDir(cfg.Policy.SessionDir)
	if err != nil || len(checkpoints) > 0 {
		t.Fatal("discovery created a persistent checkpoint")
	}
	cfg.Policy.LocalMCP = nil
	cfg.MCPServers = nil
	for _, level := range []string{"high", "high", "low"} {
		cfg.Selection.Effort = level
		if err := Run(ctx, cfg); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(cfg.Dir, "calls"))
	const want = "probe:session/new:lab/deep\nrun:session/new:lab/deep:high\nrun:session/load:lab/deep:high\nrun:session/new:lab/deep:low\n"
	if err != nil || string(data) != want {
		t.Fatalf("calls %q, err=%v", data, err)
	}
}

func TestRejectUnavailableOptionsBeforePrompt(t *testing.T) {
	cfg := optionsFixture(t)
	for _, selection := range []Selection{
		{Provider: "office", Model: "lab/deep"},
		{Provider: "office"},
		{Model: "https://example.test/model"},
		{Model: "office/deleted"},
		{Model: "office/fast", Effort: "high"},
		{Model: "lab/deep", Effort: "mode"},
	} {
		cfg.Selection = selection
		if err := Run(withDeadline(t), cfg); err == nil {
			t.Errorf("accepted %#v", selection)
		}
	}
	if _, err := os.Stat(filepath.Join(cfg.Dir, "calls")); !os.IsNotExist(err) {
		t.Fatal("submitted a prompt despite invalid selection")
	}
	cfg.Spec.Args = append(cfg.Spec.Args, "untrusted")
	cfg.Selection = Selection{}
	if _, err := Discover(withDeadline(t), cfg); err == nil {
		t.Fatal("probed a modified launch")
	}
}

// The helper starts each process at office/fast, even for session/load. It
// only offers high effort after the model changes and accepts no probe grants.
func TestOptionsChild(t *testing.T) {
	if !slices.Contains(os.Args, "-test.run=^TestOptionsChild$") || os.Getenv("LBCTL_BIN") == "" {
		return
	}
	probing := os.Getenv("LBCTL_RUN_TOKEN") == ""
	enc := json.NewEncoder(os.Stdout)
	sc := bufio.NewScanner(os.Stdin)
	model, effort, opened := "office/fast", "low", ""
	record := func(line string) {
		f, err := os.OpenFile("calls", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			os.Exit(2)
		}
		_, _ = fmt.Fprintln(f, line)
		_ = f.Close()
	}
	for sc.Scan() {
		var req struct {
			ID     int
			Method string
			Params map[string]any
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			os.Exit(3)
		}
		result := map[string]any{}
		switch req.Method {
		case "initialize":
			result["protocolVersion"] = 1
			result["agentCapabilities"] = map[string]any{"loadSession": true}
		case "session/new", "session/load":
			opened = req.Method
			result["sessionId"] = "test"
			if probing {
				if opened != "session/new" || len(req.Params["mcpServers"].([]any)) != 0 || os.Getenv("LBCTL_RUN_DIR") != "" {
					os.Exit(4)
				}
			}
		case "session/set_config_option":
			value := req.Params["value"].(string)
			if req.Params["configId"] == "model" {
				model = value
				if probing {
					record("probe:" + opened + ":" + model)
				}
			} else if req.Params["configId"] == "reasoning_effort" {
				effort = value
			} else {
				os.Exit(5)
			}
		case "session/prompt":
			record("run:" + opened + ":" + model + ":" + effort)
			result["stopReason"] = "end_turn"
		default:
			os.Exit(6)
		}
		if opened != "" && req.Method != "session/prompt" {
			values := []map[string]string{{"value": "low"}}
			if model == "lab/deep" {
				values = append(values, map[string]string{"value": "high"})
			}
			result["configOptions"] = []any{
				map[string]any{
					"type": "select", "id": "model", "currentValue": model,
					"options": []any{map[string]any{"name": "group", "options": []map[string]string{
						{"value": "office/fast"}, {"value": "lab/deep"},
					}}},
				},
				map[string]any{"type": "select", "id": "reasoning_effort", "currentValue": effort, "options": values},
			}
		}
		if enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}) != nil {
			os.Exit(7)
		}
	}
	os.Exit(0)
}

func TestACPLegacyAndOtherOptionIDs(t *testing.T) {
	model, effort := configChoices(map[string]any{"models": map[string]any{
		"availableModels": []any{map[string]any{"modelId": "gemini-1"}, map[string]any{"modelId": "https://not-an-id"}, map[string]any{"modelId": "foo bar"}},
	}})
	if model.id != "" || !slices.Equal(model.values, []string{"gemini-1"}) || effort.id != "" {
		t.Fatal("invalid legacy choices")
	}
	for _, name := range []string{"effort", "thinking", "thought_level", "reasoning_effort"} {
		_, level := configChoices(map[string]any{"configOptions": []any{
			map[string]any{"id": "mode", "type": "select", "category": "thought_level", "options": []any{map[string]any{"value": "dangerous"}}},
			map[string]any{"id": name, "type": "select", "options": []any{map[string]any{"value": "high"}, map[string]any{"value": strings.Repeat("x", 65)}}},
		}})
		if level.id != name || !slices.Equal(level.values, []string{"high"}) {
			t.Fatal("unrecognized selector", name)
		}
	}
}

func TestProbePrefersAdvertisedSessionOptions(t *testing.T) {
	const init = `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"options":{},"_meta":{"ephemeral":{}}}}}}`
	for _, test := range []struct {
		name, reply    string
		fallback, fail bool
	}{
		{"supported", `"result":{"models":{"availableModels":[{"modelId":"demo"}]}}`, false, false},
		{"method unavailable", `"error":{"code":-32601}`, true, false},
		{"authentication required", `"error":{"code":-32002}`, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			frames := make(chan frame, 3)
			frames <- frame{data: []byte(init)}
			frames <- frame{data: []byte(`{"jsonrpc":"2.0","id":2,` + test.reply + `}`)}
			frames <- frame{data: []byte(`{"jsonrpc":"2.0","id":3,"result":{"sessionId":"probe","models":{"availableModels":[{"modelId":"demo"}]}}}`)}
			var out strings.Builder
			client := acp{cfg: Config{Spec: Builtins()[0]}, frames: frames, stdin: &out}
			var opts Options
			err := client.run(withDeadline(t), "", nil, &opts)
			requests := out.String()
			if (err != nil) != test.fail || !strings.Contains(requests, "session/options") ||
				strings.Contains(requests, "session/new") != test.fallback ||
				strings.Contains(requests, `"codex":{"ephemeral":true}`) != test.fallback ||
				strings.Contains(requests, "session/prompt") || err == nil && len(opts.Models) != 1 {
				t.Fatalf("unexpected probe requests %s, catalog %#v, error %v", requests, opts, err)
			}
		})
	}
}

func TestCodexIncompatibleEfforts(t *testing.T) {
	const payload = `{"configOptions":[{"id":"reasoning_effort","type":"select","currentValue":"persistent","options":[{"value":"low"},{"value":"high"},{"value":"max"},{"value":"ultra"},{"value":"persistent"}]}]}`
	var config map[string]any
	if err := json.Unmarshal([]byte(payload), &config); err != nil {
		t.Fatal(err)
	}
	client := acp{cfg: Config{Spec: Builtins()[0]}}
	var opts Options
	if err := client.configure(t.Context(), config, &opts); err != nil || opts.CurrentEffort != "" || !slices.Equal(opts.Efforts, []string{"low", "high", "max"}) {
		t.Fatal("unexpected Codex levels", opts, err)
	}
	for _, level := range []string{"ultra", "persistent"} {
		client.cfg.Selection.Effort = level
		if err := client.configure(t.Context(), config, nil); err == nil {
			t.Fatalf("accepted incompatible %s", level)
		}
	}
	client.cfg = Config{Spec: Builtins()[1]}
	if err := client.configure(t.Context(), config, &opts); err != nil || opts.CurrentEffort != "persistent" || len(opts.Efforts) != 5 {
		t.Fatal("filtered non-Codex levels", opts, err)
	}
}

func TestProbeReportsOnlyResolvedValues(t *testing.T) {
	for _, tc := range []struct {
		name, harness, response, model, effort string
	}{
		{"current without menu", "codex", `{"configOptions":[
			{"type":"select","id":"model","currentValue":"gpt-6.3-astra","options":[]},
			{"type":"select","id":"reasoning_effort","currentValue":"low"}]}`, "gpt-6.3-astra", "low"},
		{"no current", "codex", `{"configOptions":[
			{"type":"select","id":"model","options":[{"value":"recommended"}]},
			{"type":"select","id":"effort","options":[{"value":"medium"}]}]}`, "", ""},
		{"legacy", "gemini", `{"models":{"currentModelId":"gemini-2.5-flash","availableModels":[{"modelId":"auto"}]}}`, "gemini-2.5-flash", ""},
		{"auto", "gemini", `{"models":{"currentModelId":"AUTO","availableModels":[{"modelId":"gemini-2.5-flash"}]}}`, "", ""},
		{"default effort", "claude-code", `{"configOptions":[
			{"type":"select","id":"model","currentValue":"claude-sonnet-4-6"},
			{"type":"select","id":"effort","currentValue":"Default"}]}`, "claude-sonnet-4-6", ""},
		{"qualified model", "opencode", `{"configOptions":[
			{"type":"select","id":"model","currentValue":"work/demo"},
			{"type":"select","id":"effort","currentValue":"none"}]}`, "work/demo", "none"},
		{"environment alias", "kimi", `{"configOptions":[
			{"type":"select","id":"model","currentValue":"__kimi_env_model__","options":[
				{"value":"another","name":"other"},{"value":"__kimi_env_model__","name":"fixture-k2"}]},
			{"type":"select","id":"thinking","currentValue":"on"}]}`, "fixture-k2", "on"},
		{"unreadable alias", "kimi", `{"configOptions":[
			{"type":"select","id":"model","currentValue":"__kimi_env_model__","options":[{"value":"__kimi_env_model__","name":"sk-secret"}]},
			{"type":"select","id":"thinking","currentValue":"off"}]}`, "", "off"},
		{"other aliases", "opencode", `{"configOptions":[
			{"type":"select","id":"model","currentValue":"__kimi_env_model__","options":[{"value":"__kimi_env_model__","name":"ignored"}]},
			{"type":"select","id":"effort","currentValue":"high"}]}`, "", "high"},
		{"codex ambiguous", "codex", `{"configOptions":[
			{"type":"select","id":"model","currentValue":"model"},
			{"type":"select","id":"reasoning_effort","currentValue":"ultra"}]}`, "model", ""},
		{"unsafe", "opencode", `{"configOptions":[
			{"type":"select","id":"model","currentValue":"https://example.test/model"},
			{"type":"select","id":"effort","currentValue":"lbr_sensitive"}]}`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var config map[string]any
			if err := json.Unmarshal([]byte(tc.response), &config); err != nil {
				t.Fatal(err)
			}
			client := acp{cfg: Config{Spec: Spec{ID: tc.harness}}}
			var opts Options
			if err := client.configure(t.Context(), config, &opts); err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(opts)
			if err != nil || opts.CurrentModel != tc.model || opts.CurrentEffort != tc.effort ||
				strings.Contains(string(data), `"current_model"`) != (tc.model != "") ||
				strings.Contains(string(data), `"current_effort"`) != (tc.effort != "") {
				t.Fatalf("unexpected current options: %s, err=%v", data, err)
			}
		})
	}
}

func TestOpenCodeProviderProbeDoesNotReportAnotherProvidersSettings(t *testing.T) {
	cfg := optionsFixture(t)
	cfg.Selection.Provider = "lab"
	opts, err := Discover(withDeadline(t), cfg)
	if err != nil || len(opts.Models) != 2 || opts.CurrentModel != "" || opts.CurrentEffort != "" {
		t.Fatalf("unexpected catalog from office/fast: %#v, err=%v", opts, err)
	}
}

func TestClaudeResolvedDefault(t *testing.T) {
	for _, tc := range []struct {
		harness, description, name, extra, want string
	}{
		{"claude-code", "Opus 5.6", "Opus 5.6", "", "Opus 5.6"},
		{"claude-code", "Opus 5.6", "Opus 5.5", "", ""},
		{"claude-code", "Opus 5.6", "Opus 5.6", `,{"value":"opus2","name":"Opus 5.6"}`, ""},
		{"claude-code", "Opus 5.6", "Opus 5.6", `,{"value":"default","description":"Opus 5.6"}`, ""},
		{"claude-code", "Opus 5.6 recommended", "Opus 5.6 recommended", "", ""},
		{"opencode", "Opus 5.6", "Opus 5.6", "", ""},
	} {
		var config map[string]any
		raw := fmt.Sprintf(`{"configOptions":[{"type":"select","id":"model","currentValue":"default","options":[
			{"value":"opus","name":%q},{"value":"default","description":%q}%s]}]}`, tc.name, tc.description, tc.extra)
		if err := json.Unmarshal([]byte(raw), &config); err != nil {
			t.Fatal(err)
		}
		client := acp{cfg: Config{Spec: Spec{ID: tc.harness}}}
		var opts Options
		if err := client.configure(t.Context(), config, &opts); err != nil || opts.CurrentModel != tc.want ||
			opts.Models[0].ID != "opus" || opts.Models[1].ID != "default" || opts.CurrentEffort != "" {
			t.Fatalf("unexpected resolved default for %v: %#v, err=%v", tc, opts, err)
		}
	}
}

func TestAntigravityACP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	cfg := fixture(t, "options")
	for _, spec := range Builtins() {
		if spec.ID == "antigravity" {
			cfg.Spec = spec
		}
	}
	wire, err := Canonical(cfg.Spec)
	if err != nil || string(wire) != `{"id":"antigravity","protocol":"acp-v1","command":"agy","args":["acp"]}` {
		t.Fatalf("unexpected Antigravity declaration: %s, %v", wire, err)
	}
	agy := filepath.Join(t.TempDir(), "agy")
	const shim = `#!/bin/sh
[ "$#" = 1 ] && [ "$1" = acp ] || exit 2
exec "$LBCTL_BIN" '-test.run=^TestOptionsChild$'
`
	if err := os.WriteFile(agy, []byte(shim), 0700); err != nil {
		t.Fatal(err)
	}
	cfg.Policy.Executables["agy"] = agy
	ctx := withDeadline(t)
	if _, err := Discover(ctx, cfg); err == nil {
		t.Fatal("detected agy was probed without approval")
	}
	cfg.Policy.Trusted["antigravity"] = digest(wire)
	opts, err := Discover(ctx, cfg)
	if err != nil || opts.CurrentModel != "office/fast" || opts.CurrentEffort != "low" || len(opts.Providers) != 0 {
		t.Fatalf("Antigravity options: %#v, %v", opts, err)
	}
	cfg.Selection = Selection{Model: "lab/deep", Effort: "high"}
	for range 2 {
		if err := Run(ctx, cfg); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(cfg.Dir, "calls"))
	if err != nil || string(data) != "run:session/new:lab/deep:high\nrun:session/load:lab/deep:high\n" {
		t.Fatalf("Antigravity session: %q, %v", data, err)
	}
}
