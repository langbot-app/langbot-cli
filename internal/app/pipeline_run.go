package app

import (
	"context"
	"strings"
	"time"

	"github.com/langbot-app/langbot-cli/internal/api"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
)

func (s *Service) PipelineRun(ctx context.Context, id, message string, dryRun bool, options CheckOptions) (Result, error) {
	if err := api.ValidateResourceID(id); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(message) == "" {
		return Result{}, result.New("input", i18n.T("message must not be empty"))
	}
	preflight, err := s.writePreflight(ctx, "pipeline.run", "runtime.operate", options)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	if dryRun {
		return writePlan(preflight, "pipeline.run", id), nil
	}
	client, target := s.writeClient(preflight)
	if preflight.Connection.TimeoutIsDefault {
		// Core can wait 60 seconds for a run before returning a session receipt.
		target.Timeout = 2 * time.Minute
	}
	data, err := client.PipelineRun(ctx, target, id, message)
	if err != nil {
		failure := result.AsError(err)
		if failure.Type == "result_unknown" || failure.Kind == "network" || failure.Kind == "incompatible" {
			return Result{Data: map[string]any{"status": "unknown", "pipeline_uuid": id}, Meta: preflight.Meta()}, err
		}
		return Result{Meta: preflight.Meta()}, err
	}
	value := Result{Data: data, Meta: preflight.Meta()}
	switch data["status"] {
	case "completed":
		return value, nil
	case "unknown":
		session, _ := data["session_id"].(string)
		if data["pipeline_uuid"] == id && usableRunLocator(session) && preflight.Capabilities.Operations["monitoring.messages"] {
			value.NextRead = &ReadSuggestion{
				Description: i18n.T("Look up messages in this Chat session. An empty result leaves the execution status unknown"),
				Args:        []string{"monitoring", "messages", "--pipeline", id, "--session", session},
			}
		}
		return value, result.New("network", i18n.T("Test timed out; server execution state unknown, do not retry automatically"))
	case "failed":
		messageID, _ := data["message_id"].(string)
		if data["pipeline_uuid"] == id && usableRunLocator(messageID) && preflight.Capabilities.Operations["monitoring.message_details"] {
			value.NextRead = &ReadSuggestion{
				Description: i18n.T("Inspect the recorded message for this failed Chat run"),
				Args:        []string{"monitoring", "message", "--", messageID},
			}
		}
		return value, result.New("server", i18n.T("Chat execution failed; inspect the returned error and run history"))
	default:
		return value, result.New("incompatible", i18n.T("Test response lacks a valid status; execution state unknown, do not retry automatically"))
	}
}

func usableRunLocator(id string) bool {
	return id == strings.TrimSpace(id) && !strings.Contains(id, "***") && api.ValidateResourceID(id) == nil
}
