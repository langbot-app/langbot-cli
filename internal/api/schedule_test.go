package api

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestScheduleListBuildsFiltersAndParsesRows(t *testing.T) {
	var request *http.Request
	client := Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		request = r
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"code":0,"data":{"schedules":[{"uuid":"s1"}]}}`))}, nil
	})}
	rows, err := client.Schedules(context.Background(), Target{Endpoint: "http://example.test"}, "active", "user", "agent", true)
	if err != nil {
		t.Fatalf("Schedules() error = %v", err)
	}
	if len(rows) != 1 || rows[0]["uuid"] != "s1" {
		t.Fatalf("Schedules() rows = %#v", rows)
	}
	if request.URL.Path != "/api/v1/schedules" || request.URL.Query().Get("status") != "active" || request.URL.Query().Get("owner_type") != "user" || request.URL.Query().Get("action_type") != "agent" || request.URL.Query().Get("include_archived") != "true" {
		t.Fatalf("schedule list request = %s", request.URL.String())
	}
}

func TestScheduleRunsAppendsLimitAfterResourcePath(t *testing.T) {
	var request *http.Request
	client := Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		request = r
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"code":0,"data":{"runs":[]}}`))}, nil
	})}
	if _, err := client.ScheduleRuns(context.Background(), Target{Endpoint: "http://example.test"}, "s1", 20); err != nil {
		t.Fatalf("ScheduleRuns() error = %v", err)
	}
	if request.URL.Path != "/api/v1/schedules/s1/runs" || request.URL.Query().Get("limit") != "20" {
		t.Fatalf("schedule runs request = %s", request.URL.String())
	}
}

func TestScheduleOperationRegistryCoversLifecycleRoutes(t *testing.T) {
	cases := []struct {
		method, path, id string
	}{
		{http.MethodGet, "/api/v1/schedules?status=active", "schedule.list"},
		{http.MethodGet, "/api/v1/schedules/s1", "schedule.get"},
		{http.MethodPost, "/api/v1/schedules/preview", "schedule.preview"},
		{http.MethodPost, "/api/v1/schedules/s1/trigger", "schedule.trigger"},
		{http.MethodGet, "/api/v1/schedules/s1/runs?limit=20", "schedule.runs"},
		{http.MethodPost, "/api/v1/schedules/s1/runs/r1/cancel", "schedule.run_cancel"},
		{http.MethodPut, "/api/v1/schedules/s1", "schedule.update"},
		{http.MethodDelete, "/api/v1/schedules/s1", "schedule.delete"},
	}
	for _, test := range cases {
		op, ok := ResolveOperation(test.method, test.path)
		if !ok || op.ID != test.id {
			t.Errorf("ResolveOperation(%s, %s) = %#v, %v", test.method, test.path, op, ok)
		}
	}
}
