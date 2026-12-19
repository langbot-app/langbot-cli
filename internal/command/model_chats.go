package command

import (
	"context"
	"regexp"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/redact"
	"github.com/langbot-app/langbot-cli/internal/result"
)

var modelUUID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func modelChats(ctx context.Context, service *app.Service, options app.CheckOptions, id string) (app.Result, error) {
	id = strings.ToLower(id)
	if !modelUUID.MatchString(id) {
		return app.Result{}, result.New("input", i18n.T("Enter an LLM UUID from lbctl model list --type llm"))
	}
	session, err := service.OpenOperations(ctx, options, false)
	if err != nil {
		return app.Result{}, err
	}
	const metadata = "pipeline.metadata"
	if err := session.Authorize(friendlyOperationDetails[metadata].description()); err != nil {
		return app.Result{}, err
	}
	raw, err := session.Client.OperationCall(ctx, session.Target, metadata, nil)
	if err != nil {
		return app.Result{}, err
	}
	schemas := chatRunnerSchemas(raw)
	if schemas == nil {
		return app.Result{}, result.New("incompatible", i18n.T("Missing or invalid Chat runner metadata"))
	}
	pipelines, err := session.Client.Pipelines(ctx, session.Target)
	if err != nil {
		return app.Result{}, err
	}
	chats := []map[string]any{}
	complete := true
	for _, p := range pipelines {
		role, reason := chatModelRole(p["config"], schemas, id)
		if role == "" {
			continue
		}
		row := map[string]any{"uuid": p["uuid"], "name": p["name"], "role": role}
		if reason != "" {
			row["reason"] = reason
			complete = false
		}
		chats = append(chats, row)
	}
	return session.Result(map[string]any{"model_uuid": id, "complete": complete, "chats": chats}), nil
}

// Runners with no form fields appear in the options only. An absent runner
// is different: its model selection cannot be checked.
func chatRunnerSchemas(raw any) map[string][]any {
	sections, _ := raw.([]any)
	for _, section := range sections {
		group, _ := section.(map[string]any)
		if group["name"] != "ai" {
			continue
		}
		stages, ok := group["stages"].([]any)
		if !ok {
			return nil
		}
		schemas := map[string][]any{}
		var options []any
		for _, item := range stages {
			stage, _ := item.(map[string]any)
			name, _ := stage["name"].(string)
			fields, ok := stage["config"].([]any)
			if name == "" || !ok {
				return nil
			}
			if name != "runner" {
				schemas[name] = fields
				continue
			}
			for _, raw := range fields {
				field, _ := raw.(map[string]any)
				if field["name"] == "id" {
					options, _ = field["options"].([]any)
				}
			}
		}
		available := map[string][]any{}
		for _, raw := range options {
			option, _ := raw.(map[string]any)
			if name, _ := option["name"].(string); name != "" {
				available[name] = schemas[name]
			}
		}
		return available
	}
	return nil
}

func chatModelRole(raw any, schemas map[string][]any, id string) (string, string) {
	config, ok := raw.(map[string]any)
	if !ok {
		return "unknown", "invalid_config"
	}
	ai, _ := config["ai"].(map[string]any)
	runner, _ := ai["runner"].(map[string]any)
	name, _ := runner["id"].(string)
	if name == "" {
		return "", ""
	}
	fields, known := schemas[name]
	if !known {
		return "unknown", "metadata_unavailable"
	}
	configs, _ := ai["runner_config"].(map[string]any)
	// Missing settings use the schema default. A masked object does not.
	if configs[name] == "***" || configs[name] == redact.Mask {
		return "unknown", "selection_hidden"
	}
	selected, _ := configs[name].(map[string]any)
	// Core's extract_model_selection stops at the first applicable selector,
	// even if the user deliberately cleared it.
	for _, item := range fields {
		field, _ := item.(map[string]any)
		key, _ := field["name"].(string)
		kind, _ := field["type"].(string)
		if kind == "" {
			return "unknown", "invalid_metadata"
		}
		if key == "" {
			continue
		}
		value, exists := selected[key]
		if !exists {
			value = field["default"]
		}
		primary, scalar := value.(string)
		var fallbacks []any
		switch kind {
		case "llm-model-selector", "select-llm-model":
			if !scalar {
				continue
			}
		case "model-fallback-selector":
			if pair, ok := value.(map[string]any); ok {
				primary, _ = pair["primary"].(string)
				fallbacks, _ = pair["fallbacks"].([]any)
			}
		default:
			continue
		}
		if primary == id {
			return "primary", ""
		}
		hidden := primary == "***" || primary == redact.Mask
		for _, fallback := range fallbacks {
			if fallback == id {
				return "fallback", ""
			}
			hidden = hidden || fallback == "***" || fallback == redact.Mask
		}
		if hidden {
			return "unknown", "selection_hidden"
		}
		break
	}
	return "", ""
}
