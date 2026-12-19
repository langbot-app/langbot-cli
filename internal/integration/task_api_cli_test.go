package integration_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTaskListPassesFiltersAndRendersPublicTasks(t *testing.T) {
	var query string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/v1/system/context":
			fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.view"]}}`)
		case "/api/v1/system/capabilities":
			fmt.Fprint(w, `{"code":0,"data":{"schema_version":1,"operations":{"task.list":{"supported":true}}}}`)
		case "/api/v1/system/tasks":
			query = request.URL.RawQuery
			fmt.Fprint(w, `{"code":0,"data":{"tasks":[{"id":7,"task_type":"user","kind":"extension-operation","status":"succeeded","error":null,"result":null,"created_at":1.0}]}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	requireSuccess(t, run(t, configPath, nil, "", "context", "add", "production", "--endpoint", server.URL, "--api-key-env", "KEY", "--expect-workspace", "workspace-a"))
	result := run(t, configPath, map[string]string{"KEY": "connection-secret"}, "", "--context", "production", "task", "list", "--type", "user", "--kind", "extension-operation")
	requireSuccess(t, result)
	if query != "kind=extension-operation&type=user" || !strings.Contains(result.out, `"kind": "extension-operation"`) {
		t.Fatalf("task list query=%q output=%s", query, result.out)
	}
}

func TestTaskWaitTimeoutOffersReadOnlyFollowup(t *testing.T) {
	var finished atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			t.Errorf("unexpected %s %s", request.Method, request.URL.Path)
		}
		switch request.URL.Path {
		case "/api/v1/system/context":
			fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.view"]}}`)
		case "/api/v1/system/capabilities":
			fmt.Fprint(w, `{"code":0,"data":{"schema_version":1,"operations":{"task.get":{"supported":true}}}}`)
		case "/api/v1/system/tasks/41":
			status := "running"
			if finished.Load() {
				status = "succeeded"
			}
			fmt.Fprintf(w, `{"code":0,"data":{"id":41,"task_type":"user","kind":"extension-operation","status":%q,"error":null,"result":null,"created_at":1}}`, status)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	requireSuccess(t, run(t, configPath, nil, "", "context", "add", "production", "--endpoint", server.URL, "--api-key-env", "KEY", "--expect-workspace", "workspace-a"))
	env := map[string]string{"KEY": "connection-secret"}
	r := run(t, configPath, env, "", "--context", "production", "task", "get", "41", "--wait", "--wait-timeout", "50ms")
	if r.code != 10 || r.data["error"].(map[string]any)["type"] != "wait_timeout" || r.data["data"].(map[string]any)["server_cancelled"] != false {
		t.Fatalf("local wait = %s", r.out)
	}
	steps, _ := r.data["meta"].(map[string]any)["next_steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("expected one follow-up: %s", r.out)
	}
	argv := steps[0].(map[string]any)["argv"].([]any)
	if fmt.Sprint(argv) != "[lbctl --context production task get 41]" {
		t.Fatalf("follow-up = %v", argv)
	}
	finished.Store(true)
	args := make([]string, 0, len(argv)-1)
	for _, arg := range argv[1:] {
		args = append(args, arg.(string))
	}
	readback := run(t, configPath, env, "", args...)
	requireSuccess(t, readback)
	if !strings.Contains(readback.out, `"status": "succeeded"`) {
		t.Fatalf("task readback = %s", readback.out)
	}
}

func TestControlledAPIPostUsesReadSemantics(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/v1/system/context":
			fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.view"]}}`)
		case "/api/v1/system/capabilities":
			fmt.Fprint(w, `{"code":0,"data":{"schema_version":1,"operations":{"knowledge_base.retrieve":{"supported":true}}}}`)
		case "/api/v1/knowledge/bases/kb-a/retrieve":
			data, _ := io.ReadAll(request.Body)
			body = string(data)
			fmt.Fprint(w, `{"code":0,"data":{"results":[],"token_count":12}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	requireSuccess(t, run(t, configPath, nil, "", "context", "add", "production", "--endpoint", server.URL, "--api-key-env", "KEY", "--expect-workspace", "workspace-a"))
	result := run(
		t,
		configPath,
		map[string]string{"KEY": "connection-secret"},
		`{"query":"hello"}`,
		"--context", "production", "api", "post", "/api/v1/knowledge/bases/kb-a/retrieve", "--file", "-",
	)
	requireSuccess(t, result)
	if !strings.Contains(body, `"query":"hello"`) || !strings.Contains(result.out, `"token_count": 12`) {
		t.Fatalf("api post body=%q output=%s", body, result.out)
	}
}

func TestControlledAPIRejectsUnknownPostBeforeReadingBody(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "missing.yaml")
	result := runLookup(
		t,
		configPath,
		nil,
		func(string) (string, bool) { return "", false },
		panicReader{},
		"api", "post", "/api/v1/unknown", "--file", "-",
	)
	if result.code == 0 || result.data["ok"] != false {
		t.Fatalf("unknown API path was accepted: %s", result.out)
	}
}
