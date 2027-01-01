package harness

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCodexLocalProviders(t *testing.T) {
	home := t.TempDir()
	if len(codexProviders(home)) != 0 {
		t.Fatal("empty runtime advertised providers")
	}
	dir := filepath.Join(home, ".codex")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "config.toml")
	const contents = `model_provider = "openai"
[model_providers.work]
name = "Work"
base_url = "https://not-an-id.invalid"
[model_providers.work.http_headers]
Header="not-a-label"
[model_providers."office.lab"]
name = "Office"
[model_providers."unsafe id"]
name = "Wrong"
`
	if err := os.WriteFile(config, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if ids := codexProviders(home); !slices.Equal(ids, []string{"office.lab", "openai", "work"}) {
		t.Fatalf("provider IDs: %v", ids)
	}
	cfg := Config{Spec: Builtins()[0]}
	if env, err := applyProvider(cfg, home); err != nil || len(env) != 0 {
		t.Fatal("default must inherit")
	}
	cfg.Selection.Provider = "work"
	if env, err := applyProvider(cfg, home); err != nil || !slices.Equal(env, []string{"MODEL_PROVIDER=work"}) {
		t.Fatal("provider override")
	}
	if _, err := applyProvider(cfg, t.TempDir()); err == nil {
		t.Fatal("provider crossed machines")
	}
	if data, err := os.ReadFile(config); err != nil || string(data) != contents {
		t.Fatal("configuration modified")
	}
	if err := os.WriteFile(config, []byte("broken TOML"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := applyProvider(cfg, home); err == nil {
		t.Fatal("stale selection accepted")
	}
}

func TestCodexProviderIdentifierLimits(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".codex")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 64)
	data := "[model_providers." + id + "]\nname='visible'\n[model_providers." + id + "x]\nname='invalid'\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(codexProviders(home), []string{id}) {
		t.Fatal("bad length limit")
	}
}
