package harness

import (
	"errors"
	"io"
	"os"
	"slices"
	"sort"

	"github.com/pelletier/go-toml/v2"
)

// Only read provider identifiers from the same local home the adapter will
// actually use. Never return endpoints, environment names or provider settings.
func codexProviders(home string) []string {
	if home == "" {
		return nil
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil
	}
	defer root.Close()
	const name = ".codex/config.toml"
	const maxSize = 1 << 20
	info, err := root.Stat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSize {
		return nil
	}
	file, err := root.Open(name)
	if err != nil {
		return nil
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	var cfg struct {
		Current   string              `toml:"model_provider"`
		Providers map[string]struct{} `toml:"model_providers"`
	}
	if err != nil || len(data) > maxSize || toml.Unmarshal(data, &cfg) != nil {
		return nil
	}
	var ids []string
	for id := range cfg.Providers {
		if optionID.MatchString(id) {
			ids = append(ids, id)
		}
	}
	if optionID.MatchString(cfg.Current) && !slices.Contains(ids, cfg.Current) {
		ids = append(ids, cfg.Current)
	}
	sort.Strings(ids)
	return ids[:min(64, len(ids))]
}

// codex-acp applies MODEL_PROVIDER at process startup. No shared config
// edits are needed, even for concurrent agents using different providers.
func applyProvider(cfg Config, home string) ([]string, error) {
	id := cfg.Selection.Provider
	if id == "" || cfg.Spec.ID != "codex" {
		return nil, nil
	}
	if cfg.Spec.Protocol != "acp-v1" || cfg.Spec.Command != "codex-acp" || !slices.Contains(codexProviders(home), id) {
		return nil, errors.New("Codex provider is not available on this runtime")
	}
	return []string{"MODEL_PROVIDER=" + id}, nil
}
