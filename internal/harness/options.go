package harness

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Selection only carries option IDs. Local paths, endpoints, environment
// settings and credentials are never supplied by the Core.
type Selection struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
}

type ModelOption struct {
	ID       string   `json:"id"`
	Provider string   `json:"provider,omitempty"`
	Efforts  []string `json:"efforts,omitempty"`
}

type Options struct {
	CurrentModel  string        `json:"current_model,omitempty"`
	CurrentEffort string        `json:"current_effort,omitempty"`
	Providers     []string      `json:"providers"`
	Models        []ModelOption `json:"models"`
	Efforts       []string      `json:"efforts"`
}

// Discover uses the same executable pin and process lifetime as a run, but
// never restores a thread, supplies run grants, or submits a prompt. The host
// provides an empty working directory within its approved local policy root.
func Discover(ctx context.Context, cfg Config) (Options, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var out Options
	cfg.Policy.LocalMCP = nil
	cfg = Config{Spec: cfg.Spec, Policy: cfg.Policy, Dir: cfg.Dir, Selection: cfg.Selection}
	err := run(ctx, cfg, &out)
	return out, err
}

var optionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var modelID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_+.,:/@~\[\]-]{0,159}$`)

func validModel(id string) bool {
	return modelID.MatchString(id) && !strings.Contains(id, "//") && !strings.Contains(id, "..")
}

func (cfg Config) validateSelection(probing bool) error {
	s := cfg.Selection
	if cfg.Spec.Protocol != "acp-v1" || s.Model != "" && !validModel(s.Model) ||
		s.Effort != "" && (probing || !optionID.MatchString(s.Effort)) {
		return errors.New("invalid ACP model selection")
	}
	if s.Provider != "" {
		if !optionID.MatchString(s.Provider) {
			return errors.New("invalid ACP provider")
		}
		switch cfg.Spec.ID {
		case "codex": // Checked against the local Codex configuration at startup.
		case "opencode":
			provider, name, _ := strings.Cut(s.Model, "/")
			if (s.Model != "" || !probing) && (provider != s.Provider || name == "") {
				return errors.New("select a model from the chosen OpenCode provider")
			}
		default:
			return errors.New("provider selection is not supported by this harness")
		}
	}
	return nil
}

type choice struct {
	id, current, resolvedName string
	values                    []string
}

var claudeVersion = regexp.MustCompile(`^[A-Za-z]{2,24} [0-9]{1,3}(\.[0-9]{1,3}){0,2}$`)

// claude-agent-acp labels its resolved default with a concrete model's
// versioned name. Only return a unique, independently listed match.
func claudeDefaultName(rows []any) string {
	var name string
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		if row["value"] == "default" {
			desc, _ := row["description"].(string)
			if name != "" || !claudeVersion.MatchString(desc) {
				return ""
			}
			name = desc
		}
	}
	matches := 0
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		id, _ := row["value"].(string)
		if row["name"] == name && currentID(id, validModel) != "" {
			matches++
		}
	}
	if matches != 1 {
		return ""
	}
	return name
}

// Allow only model/effort selectors. In particular, mode or permission
// selectors must not be addressable through this protocol.
func configChoices(response map[string]any) (model, effort choice) {
	options, _ := response["configOptions"].([]any)
	for _, raw := range options {
		item, _ := raw.(map[string]any)
		id, _ := item["id"].(string)
		if item["type"] != "select" {
			continue
		}
		var target *choice
		limit, valid := 16, optionID.MatchString
		switch id {
		case "model":
			target, limit, valid = &model, 512, validModel
		case "effort", "reasoning_effort", "thinking", "thought_level":
			target = &effort
		default:
			continue
		}
		if target.id != "" {
			continue
		}
		target.id = id
		target.current, _ = item["currentValue"].(string)
		values, _ := item["options"].([]any)
		if id == "model" && target.current == "default" {
			target.resolvedName = claudeDefaultName(values)
		}
		// ACP select options can be flat or grouped under a provider label.
		for _, entry := range values {
			group, _ := entry.(map[string]any)
			nested, grouped := group["options"].([]any)
			if !grouped {
				nested = []any{entry}
			}
			for _, sub := range nested {
				val, _ := sub.(map[string]any)
				target.add(val["value"], valid, limit)
				// Kimi names its environment model on the matching row. Keep
				// the opaque selector unchanged for session/set_config_option.
				if id == "model" && target.current == "__kimi_env_model__" && val["value"] == target.current {
					target.resolvedName, _ = val["name"].(string)
				}
			}
		}
	}
	// Gemini and earlier clients expose the legacy session/set_model API.
	if model.id == "" {
		state, _ := response["models"].(map[string]any)
		model.current, _ = state["currentModelId"].(string)
		values, _ := state["availableModels"].([]any)
		for _, raw := range values {
			info, _ := raw.(map[string]any)
			model.add(info["modelId"], validModel, 512)
		}
	}
	return
}

func (o *choice) add(raw any, valid func(string) bool, limit int) {
	if v, ok := raw.(string); ok && len(o.values) < limit && valid(v) && !slices.Contains(o.values, v) {
		o.values = append(o.values, v)
	}
}

// A resolved value may be absent from the menu. Never substitute a menu
// entry or expose a symbolic default as the effective setting.
func currentID(value string, valid func(string) bool) string {
	if !valid(value) {
		return ""
	}
	lower := strings.ToLower(value)
	switch lower {
	case "auto", "default", "unknown", "inherit":
		return ""
	}
	if strings.HasPrefix(lower, "__") && strings.HasSuffix(lower, "__") {
		return ""
	}
	for _, prefix := range []string{"sk-", "sk_", "lbg_", "lbr_", "lbp_", "lbd_", "ghp_", "github_pat_", "bearer"} {
		if strings.HasPrefix(lower, prefix) {
			return ""
		}
	}
	return value
}

// Only the currently selected model has an authoritative list of effort
// levels. Query a new model in a throwaway session to get its own levels.
func (o *Options) setModels(id string, model, effort choice) {
	current := model.current
	if id == "kimi" && current == "__kimi_env_model__" {
		current = model.resolvedName
	}
	o.CurrentModel = currentID(current, validModel)
	if id == "claude-code" && current == "default" {
		o.CurrentModel = model.resolvedName
	}
	o.CurrentEffort = currentID(effort.current, optionID.MatchString)
	o.Efforts = effort.values
	for _, value := range model.values {
		opt := ModelOption{ID: value}
		if value == model.current {
			opt.Efforts = effort.values
		}
		if id == "opencode" {
			if provider, rest, ok := strings.Cut(value, "/"); ok && rest != "" && optionID.MatchString(provider) {
				opt.Provider = provider
				if len(o.Providers) < 64 && !slices.Contains(o.Providers, provider) {
					o.Providers = append(o.Providers, provider)
				}
			}
		}
		o.Models = append(o.Models, opt)
	}
}

func (a *acp) configure(ctx context.Context, created map[string]any, probe *Options) error {
	s := a.cfg.Selection
	model, effort := configChoices(created)
	if s.Model != "" && !slices.Contains(model.values, s.Model) {
		return errors.New("requested model is unavailable on this runtime")
	}
	if s.Model != "" && model.current != s.Model {
		if model.id == "" {
			if _, err := a.request(ctx, "session/set_model", map[string]any{"sessionId": a.session, "modelId": s.Model}); err != nil {
				return err
			}
			model.current = s.Model
			// A legacy switch returns no effort catalog for the new model.
			effort = choice{}
		} else {
			updated, err := a.setOption(ctx, model.id, s.Model)
			if err != nil {
				return err
			}
			model, effort = configChoices(updated)
			if model.current != s.Model {
				return errors.New("ACP did not apply the selected model")
			}
		}
	}
	// With codex-acp 2.18.0 and Codex CLI 0.180.0, the advertised ultra and
	// persistent options reach /responses as xhigh and disabled respectively.
	// Exclude these ambiguous choices for Codex, including old saved values.
	if a.cfg.Spec.ID == "codex" {
		ambiguous := func(v string) bool { return v == "ultra" || v == "persistent" }
		effort.values = slices.DeleteFunc(effort.values, ambiguous)
		if ambiguous(strings.ToLower(effort.current)) {
			effort.current = ""
		}
	}
	if probe != nil {
		probe.setModels(a.cfg.Spec.ID, model, effort)
		// OpenCode switches providers by selecting a fully qualified model.
		// A provider-only probe still sees the previous provider's defaults.
		if a.cfg.Spec.ID == "opencode" && s.Provider != "" && !strings.HasPrefix(probe.CurrentModel, s.Provider+"/") {
			probe.CurrentModel, probe.CurrentEffort = "", ""
		}
		return nil
	}
	if s.Effort != "" && !slices.Contains(effort.values, s.Effort) {
		return errors.New("requested effort is unavailable for this model")
	}
	if s.Effort != "" && effort.current != s.Effort {
		updated, err := a.setOption(ctx, effort.id, s.Effort)
		if err != nil {
			return err
		}
		actual, level := configChoices(updated)
		if level.current != s.Effort || s.Model != "" && actual.current != s.Model {
			return errors.New("ACP did not apply the selected effort and model")
		}
	}
	return nil
}

func (a *acp) setOption(ctx context.Context, id, value string) (map[string]any, error) {
	return a.request(ctx, "session/set_config_option", map[string]any{"sessionId": a.session, "configId": id, "value": value})
}
