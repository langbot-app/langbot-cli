package app

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/api"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
)

func scheduleTarget(preflight WritePreflight) api.Target {
	return api.Target{Endpoint: preflight.Connection.Endpoint, APIKey: preflight.Connection.APIKey, UserToken: preflight.Connection.UserToken, Timeout: preflight.Connection.Timeout}
}

func (s *Service) scheduleRead(ctx context.Context, operation string, options CheckOptions) (WritePreflight, api.Client, error) {
	preflight, err := s.readPreflight(ctx, operation, "resource.view", options)
	return preflight, api.Client{Transport: s.deps.Transport}, err
}

func (s *Service) ScheduleList(ctx context.Context, status, ownerType, actionType string, includeArchived bool, options CheckOptions) (Result, error) {
	preflight, client, err := s.scheduleRead(ctx, "schedule.list", options)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	rows, err := client.Schedules(ctx, scheduleTarget(preflight), status, ownerType, actionType, includeArchived)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	for _, row := range rows {
		row["schedule"] = scheduleDescription(row)
		row["recent_runs"] = recentRunSummary(row["recent_runs_json"])
	}
	return Result{Data: map[string]any{"schedules": rows}, Meta: preflight.Meta()}, nil
}

func scheduleDescription(row map[string]any) string {
	switch row["schedule_type"] {
	case "cron":
		if value, ok := row["cron_expression"].(string); ok {
			return value
		}
	case "interval":
		return fmt.Sprintf("every %v seconds", row["interval_seconds"])
	case "once":
		return fmt.Sprintf("once at %v", row["run_at"])
	}
	return ""
}

func recentRunSummary(value any) string {
	items, ok := value.([]any)
	if !ok {
		return ""
	}
	resultValue := make([]string, 0, len(items))
	for _, item := range items {
		status := ""
		if row, ok := item.(map[string]any); ok {
			status, _ = row["status"].(string)
		}
		symbol := "·"
		switch status {
		case "completed":
			symbol = "✓"
		case "failed", "interrupted":
			symbol = "✗"
		case "running":
			symbol = "…"
		case "skipped", "cancelled":
			symbol = "–"
		}
		resultValue = append(resultValue, symbol)
	}
	return strings.Join(resultValue, " ")
}

func (s *Service) ScheduleGet(ctx context.Context, identifier string, options CheckOptions) (Result, error) {
	preflight, client, err := s.scheduleRead(ctx, "schedule.get", options)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	row, err := client.Schedule(ctx, scheduleTarget(preflight), identifier)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	return Result{Data: map[string]any{"schedule": row}, Meta: preflight.Meta()}, nil
}

func (s *Service) SchedulePreview(ctx context.Context, body map[string]any, options CheckOptions) (Result, error) {
	preflight, client, err := s.scheduleRead(ctx, "schedule.preview", options)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	row, err := client.SchedulePreview(ctx, scheduleTarget(preflight), body)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	return Result{Data: row, Meta: preflight.Meta()}, nil
}

func (s *Service) ScheduleRuns(ctx context.Context, identifier string, limit int, options CheckOptions) (Result, error) {
	if limit < 1 || limit > 500 {
		return Result{}, result.New("input", i18n.T("limit must be 1..500"))
	}
	preflight, client, err := s.scheduleRead(ctx, "schedule.runs", options)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	rows, err := client.ScheduleRuns(ctx, scheduleTarget(preflight), identifier, limit)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	return Result{Data: map[string]any{"runs": rows}, Meta: preflight.Meta()}, nil
}

func (s *Service) ScheduleCreate(ctx context.Context, body map[string]any, options CheckOptions) (Result, error) {
	return s.scheduleWrite(ctx, "schedule.create", http.MethodPost, "", body, options)
}

func (s *Service) ScheduleUpdate(ctx context.Context, identifier string, body map[string]any, options CheckOptions) (Result, error) {
	return s.scheduleWrite(ctx, "schedule.update", http.MethodPut, identifier, body, options)
}

func (s *Service) scheduleWrite(ctx context.Context, operation, method, identifier string, body map[string]any, options CheckOptions) (Result, error) {
	preflight, err := s.WritePreflight(ctx, operation, options)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	client := api.Client{Transport: s.deps.Transport}
	var row map[string]any
	if method == http.MethodPost && identifier == "" {
		row, err = client.ScheduleCreate(ctx, scheduleTarget(preflight), body)
	} else {
		row, err = client.ScheduleUpdate(ctx, scheduleTarget(preflight), identifier, body)
	}
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	return Result{Data: map[string]any{"schedule": row}, Meta: preflight.Meta()}, nil
}

func (s *Service) ScheduleAction(ctx context.Context, operation, identifier, action string, body map[string]any, options CheckOptions) (Result, error) {
	preflight, err := s.WritePreflight(ctx, operation, options)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	data, err := (api.Client{Transport: s.deps.Transport}).ScheduleAction(ctx, scheduleTarget(preflight), identifier, action, body)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	return Result{Data: data, Meta: preflight.Meta()}, nil
}

func (s *Service) ScheduleDelete(ctx context.Context, identifier string, confirmed bool, options CheckOptions) (Result, error) {
	if !confirmed {
		return Result{}, result.New("input", i18n.T("Deleting a schedule requires --yes"))
	}
	preflight, err := s.WritePreflight(ctx, "schedule.delete", options)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	data, err := (api.Client{Transport: s.deps.Transport}).ScheduleDelete(ctx, scheduleTarget(preflight), identifier)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	return Result{Data: data, Meta: preflight.Meta()}, nil
}

func (s *Service) ScheduleTrigger(ctx context.Context, identifier string, wait bool, options CheckOptions) (Result, error) {
	resultValue, err := s.ScheduleAction(ctx, "schedule.trigger", identifier, "trigger", nil, options)
	if err != nil || !wait {
		return resultValue, err
	}
	status := ""
	if row, ok := resultValue.Data.(map[string]any); ok {
		status, _ = row["status"].(string)
	}
	if status != "completed" {
		return resultValue, result.New("server", i18n.T("Scheduled run did not complete successfully"))
	}
	return resultValue, nil
}

func (s *Service) ScheduleRunCancel(ctx context.Context, identifier, runIdentifier string, options CheckOptions) (Result, error) {
	preflight, err := s.WritePreflight(ctx, "schedule.run_cancel", options)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	data, err := (api.Client{Transport: s.deps.Transport}).ScheduleRunCancel(ctx, scheduleTarget(preflight), identifier, strings.TrimSpace(runIdentifier))
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	return Result{Data: data, Meta: preflight.Meta()}, nil
}
