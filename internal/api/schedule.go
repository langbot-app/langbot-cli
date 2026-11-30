package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/result"
)

const schedulesPath = "/api/v1/schedules"

// ScheduleRequest is the common authenticated transport used by the schedule
// resource. Core returns the resource payload in the normal API envelope.
func (c Client) ScheduleRequest(ctx context.Context, target Target, method, path string, body map[string]any) (any, error) {
	if !strings.HasPrefix(path, schedulesPath) {
		return nil, result.New("input", "invalid schedule path")
	}
	var reader io.Reader
	if method != http.MethodGet && method != http.MethodDelete {
		encoded, err := json.Marshal(bodyOrEmpty(body))
		if err != nil || len(encoded) > maxRequestBytes {
			return nil, result.New("input", "schedule request body is invalid or too large")
		}
		reader = bytes.NewReader(encoded)
	}
	resp, err := c.do(ctx, target, method, path, reader, method != http.MethodGet)
	if err != nil {
		return nil, err
	}
	return redactConnectionSecret(resp.Data, target.secret()), nil
}

func (c Client) Schedules(ctx context.Context, target Target, status, ownerType, actionType string, includeArchived bool) ([]map[string]any, error) {
	query := url.Values{}
	for key, value := range map[string]string{"status": status, "owner_type": ownerType, "action_type": actionType} {
		if strings.TrimSpace(value) != "" {
			query.Set(key, value)
		}
	}
	if includeArchived {
		query.Set("include_archived", "true")
	}
	path := schedulesPath
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	data, err := c.ScheduleRequest(ctx, target, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	object, ok := data.(map[string]any)
	if !ok {
		return nil, result.New("incompatible", "invalid schedule list response")
	}
	rows, ok := object["schedules"].([]any)
	if !ok {
		return nil, result.New("incompatible", "invalid schedule list response")
	}
	resultRows := make([]map[string]any, 0, len(rows))
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			return nil, result.New("incompatible", "invalid schedule response")
		}
		resultRows = append(resultRows, row)
	}
	return resultRows, nil
}

func (c Client) Schedule(ctx context.Context, target Target, identifier string) (map[string]any, error) {
	path, err := resourcePath(schedulesPath, identifier)
	if err != nil {
		return nil, err
	}
	data, err := c.ScheduleRequest(ctx, target, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	row, ok := data.(map[string]any)
	if !ok {
		return nil, result.New("incompatible", "invalid schedule response")
	}
	return row, nil
}

func (c Client) SchedulePreview(ctx context.Context, target Target, body map[string]any) (map[string]any, error) {
	data, err := c.ScheduleRequest(ctx, target, http.MethodPost, schedulesPath+"/preview", body)
	if err != nil {
		return nil, err
	}
	row, ok := data.(map[string]any)
	if !ok {
		return nil, result.New("incompatible", "invalid schedule preview response")
	}
	return row, nil
}

func (c Client) ScheduleCreate(ctx context.Context, target Target, body map[string]any) (map[string]any, error) {
	data, err := c.ScheduleRequest(ctx, target, http.MethodPost, schedulesPath, body)
	if err != nil {
		return nil, err
	}
	row, ok := data.(map[string]any)
	if !ok {
		return nil, result.New("incompatible", "invalid schedule create response")
	}
	return row, nil
}

func (c Client) ScheduleUpdate(ctx context.Context, target Target, identifier string, body map[string]any) (map[string]any, error) {
	path, err := resourcePath(schedulesPath, identifier)
	if err != nil {
		return nil, err
	}
	data, err := c.ScheduleRequest(ctx, target, http.MethodPut, path, body)
	if err != nil {
		return nil, err
	}
	row, ok := data.(map[string]any)
	if !ok {
		return nil, result.New("incompatible", "invalid schedule update response")
	}
	return row, nil
}

func (c Client) ScheduleAction(ctx context.Context, target Target, identifier, action string, body map[string]any) (any, error) {
	if action != "pause" && action != "resume" && action != "archive" && action != "trigger" {
		return nil, result.New("input", "invalid schedule action")
	}
	path, err := resourcePath(schedulesPath, identifier)
	if err != nil {
		return nil, err
	}
	return c.ScheduleRequest(ctx, target, http.MethodPost, path+"/"+action, body)
}

func (c Client) ScheduleDelete(ctx context.Context, target Target, identifier string) (any, error) {
	path, err := resourcePath(schedulesPath, identifier)
	if err != nil {
		return nil, err
	}
	return c.ScheduleRequest(ctx, target, http.MethodDelete, path, nil)
}

func (c Client) ScheduleRuns(ctx context.Context, target Target, identifier string, limit int) ([]map[string]any, error) {
	path, err := resourcePath(schedulesPath, identifier)
	if err != nil {
		return nil, err
	}
	path += "/runs"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	data, err := c.ScheduleRequest(ctx, target, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	object, ok := data.(map[string]any)
	if !ok {
		return nil, result.New("incompatible", "invalid schedule runs response")
	}
	raw, ok := object["runs"].([]any)
	if !ok {
		return nil, result.New("incompatible", "invalid schedule runs response")
	}
	rows := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		row, ok := item.(map[string]any)
		if !ok {
			return nil, result.New("incompatible", "invalid schedule run response")
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (c Client) ScheduleRunCancel(ctx context.Context, target Target, identifier, runIdentifier string) (any, error) {
	path, err := resourcePath(schedulesPath, identifier)
	if err != nil {
		return nil, err
	}
	runPath, err := resourcePath(path+"/runs", runIdentifier)
	if err != nil {
		return nil, err
	}
	return c.ScheduleRequest(ctx, target, http.MethodPost, runPath+"/cancel", nil)
}
