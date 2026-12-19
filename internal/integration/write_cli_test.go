package integration_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBotWriteCommandsDryRunConfirmAndReadBack(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	const key = "bot-write-key"
	botExists := false
	var botBody map[string]any
	var writes []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != key {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"code":401,"data":null}`)
			return
		}
		switch r.URL.Path {
		case "/api/v1/system/context":
			fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.manage","resource.view"]}}`)
		case "/api/v1/system/capabilities":
			fmt.Fprint(w, `{"code":0,"data":{"schema_version":1,"operations":{"bot.get":{"supported":true},"bot.create":{"supported":true},"bot.update":{"supported":true},"bot.delete":{"supported":true}}}}`)
		case "/api/v1/platform/bots":
			if err := json.NewDecoder(r.Body).Decode(&botBody); err != nil {
				t.Error(err)
			}
			botBody["uuid"] = "bot-a"
			writes = append(writes, r.Method+" "+r.URL.Path)
			botExists = true
			fmt.Fprint(w, `{"code":0,"data":{"uuid":"bot-a"}}`)
		case "/api/v1/platform/bots/bot-a":
			switch r.Method {
			case http.MethodGet:
				if !botExists {
					w.WriteHeader(http.StatusNotFound)
					fmt.Fprint(w, `{"code":-1,"data":null}`)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"bot": botBody}})
			case http.MethodPut:
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				for field, value := range body {
					botBody[field] = value
				}
				writes = append(writes, r.Method+" "+r.URL.Path)
				fmt.Fprint(w, `{"code":0,"data":null}`)
			case http.MethodDelete:
				writes = append(writes, r.Method+" "+r.URL.Path)
				botExists = false
				fmt.Fprint(w, `{"code":0,"data":null}`)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"code":-1,"data":null}`)
		}
	}))
	defer server.Close()

	configureWriteContext(t, configPath, server.URL, "BOT_KEY")
	bodyPath := filepath.Join(t.TempDir(), "bot.yaml")
	if err := os.WriteFile(bodyPath, []byte("name: Bot A\ndescription: test\nadapter: http_bot\nadapter_config:\n  token: bot-secret\nenable: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"BOT_KEY": key}
	dryRun := run(t, configPath, env, "", "bot", "create", "--file", bodyPath, "--dry-run")
	requireSuccess(t, dryRun)
	if len(writes) != 0 || dryRun.data["data"].(map[string]any)["server_write"] != false {
		t.Fatalf("dry-run wrote data: writes=%v output=%s", writes, dryRun.out)
	}
	created := run(t, configPath, env, "", "bot", "create", "--file", bodyPath)
	requireSuccess(t, created)
	if data := created.data["data"].(map[string]any); data["uuid"] != "bot-a" || data["verified"] != false || data["verification"].(map[string]any)["observable_fields_match"] != true {
		t.Fatalf("create did not read back: %s", created.out)
	}
	if strings.Contains(created.out, "bot-secret") {
		t.Fatalf("create output exposed resource secret: %s", created.out)
	}
	updated := run(t, configPath, env, "", "bot", "update", "bot-a", "--file", bodyPath)
	requireSuccess(t, updated)
	withoutYes := run(t, configPath, env, "", "bot", "delete", "bot-a")
	if withoutYes.code != 2 || len(writes) != 2 {
		t.Fatalf("delete without confirmation was not stopped: writes=%v output=%s", writes, withoutYes.out)
	}
	deleted := run(t, configPath, env, "", "bot", "delete", "bot-a", "--yes")
	requireSuccess(t, deleted)
	if got := strings.Join(writes, "|"); got != "POST /api/v1/platform/bots|PUT /api/v1/platform/bots/bot-a|DELETE /api/v1/platform/bots/bot-a" {
		t.Fatalf("bot writes = %s", got)
	}
}

func TestBotRoutingWriteReadback(t *testing.T) {
	const binding = `[{"event_pattern":"message.received","target_type":"pipeline","target_uuid":"pipeline-a","enabled":true,"filters":[]}]`
	const processor = `[{"processor_uuid":"processor-a","enabled":true}]`
	for _, action := range []string{"create", "update"} {
		for _, test := range []struct {
			name, bindings, processors, mismatch string
		}{
			{name: "saved event binding", bindings: binding, processors: `[]`},
			{name: "saved plugin processor", bindings: `[]`, processors: processor},
			{name: "cleared lists", bindings: `[]`, processors: `[]`},
			{name: "changed binding", bindings: binding, processors: processor, mismatch: "binding"},
			{name: "changed processor", bindings: binding, processors: processor, mismatch: "processor"},
			{name: "missing binding", bindings: binding, processors: processor, mismatch: "event_bindings"},
			{name: "missing processor", bindings: binding, processors: processor, mismatch: "plugin_processors"},
		} {
			t.Run(action+"/"+test.name, func(t *testing.T) {
				body := fmt.Sprintf(`{"name":"HTTP Bot","adapter":"http_bot","enable":true,"adapter_config":{"inbound_secret":"routing-test-private-secret"},"event_bindings":%s,"plugin_processors":%s}`, test.bindings, test.processors)
				var bot map[string]any
				if err := json.Unmarshal([]byte(body), &bot); err != nil {
					t.Fatal(err)
				}
				bot["uuid"] = "bot-a"
				for _, raw := range bot["event_bindings"].([]any) {
					binding := raw.(map[string]any)
					binding["id"], binding["priority"], binding["description"], binding["order"] = "binding-a", 0, "", 0
				}
				switch test.mismatch {
				case "binding":
					bot["event_bindings"].([]any)[0].(map[string]any)["target_uuid"] = "different-pipeline"
				case "processor":
					bot["plugin_processors"].([]any)[0].(map[string]any)["enabled"] = false
				case "event_bindings", "plugin_processors":
					delete(bot, test.mismatch)
				}
				var writes atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/api/v1/system/context":
						fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.manage","resource.view"]}}`)
					case "/api/v1/system/capabilities":
						fmt.Fprint(w, capabilitiesJSON("bot.create", "bot.update", "bot.get"))
					case "/api/v1/platform/bots", "/api/v1/platform/bots/bot-a":
						if r.Method == http.MethodGet && r.URL.Path == "/api/v1/platform/bots/bot-a" {
							_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"bot": bot}})
							return
						}
						if action == "create" && r.Method == http.MethodPost && r.URL.Path == "/api/v1/platform/bots" || action == "update" && r.Method == http.MethodPut && r.URL.Path == "/api/v1/platform/bots/bot-a" {
							writes.Add(1)
							fmt.Fprint(w, `{"code":0,"data":{"uuid":"bot-a"}}`)
							return
						}
						writeCLIError(w, http.StatusMethodNotAllowed)
					default:
						writeCLIError(w, http.StatusNotFound)
					}
				}))
				defer server.Close()
				configPath := filepath.Join(t.TempDir(), "config.yaml")
				configureWriteContext(t, configPath, server.URL, "BOT_KEY")
				args := []string{"bot", action}
				if action == "update" {
					args = append(args, "bot-a")
				}
				got := run(t, configPath, map[string]string{"BOT_KEY": "workspace-private-key"}, body, append(args, "--file", "-")...)
				if test.mismatch == "" {
					requireSuccess(t, got)
				} else if got.code == 0 || got.data["error"].(map[string]any)["type"] != "verification_failed" {
					t.Fatalf("changed or missing routing was accepted: %s", got.out)
				}
				data := got.data["data"].(map[string]any)
				verification := data["verification"].(map[string]any)
				if data["uuid"] != "bot-a" || verification["observable_fields_match"] != (test.mismatch == "") || data["verified"] != false || writes.Load() != 1 {
					t.Fatalf("incorrect write outcome or retried request: writes=%d output=%s", writes.Load(), got.out)
				}
				if strings.Contains(got.out, "routing-test-private-secret") {
					t.Fatalf("routing readback exposed a credential: %s", got.out)
				}
			})
		}
	}
}

func TestPipelineApplyCreateUpdateAndPartialResult(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	const key = "pipeline-write-key"
	var writes []string
	failNextUpdate := false
	var pipelineBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/system/context":
			fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.manage","resource.view"]}}`)
		case "/api/v1/system/capabilities":
			fmt.Fprint(w, `{"code":0,"data":{"schema_version":1,"operations":{"pipeline.get":{"supported":true},"pipeline.create":{"supported":true},"pipeline.update":{"supported":true}}}}`)
		case "/api/v1/pipelines":
			if err := json.NewDecoder(r.Body).Decode(&pipelineBody); err != nil {
				t.Error(err)
			}
			writes = append(writes, r.Method+" "+r.URL.Path+" "+pipelineBody["name"].(string))
			pipelineBody["uuid"] = "pipeline-a"
			fmt.Fprint(w, `{"code":0,"data":{"uuid":"pipeline-a"}}`)
		case "/api/v1/pipelines/pipeline-a":
			if r.Method == http.MethodPut {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				writes = append(writes, r.Method+" "+r.URL.Path+" "+body["name"].(string))
				if failNextUpdate {
					failNextUpdate = false
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"code":-1,"data":null}`)
					return
				}
				for field, value := range body {
					pipelineBody[field] = value
				}
				fmt.Fprint(w, `{"code":0,"data":null}`)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"pipeline": pipelineBody}})
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"code":-1,"data":null}`)
		}
	}))
	defer server.Close()

	configureWriteContext(t, configPath, server.URL, "PIPELINE_KEY")
	env := map[string]string{"PIPELINE_KEY": key}
	createPath := filepath.Join(t.TempDir(), "pipeline.yaml")
	if err := os.WriteFile(createPath, []byte("name: Chat A\ndescription: test\nconfig:\n  token: pipeline-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	created := run(t, configPath, env, "", "pipeline", "apply", "--file", createPath)
	requireSuccess(t, created)
	if strings.Contains(created.out, "pipeline-secret") {
		t.Fatalf("apply output exposed resource secret: %s", created.out)
	}
	updatePath := filepath.Join(t.TempDir(), "pipeline-update.json")
	if err := os.WriteFile(updatePath, []byte(`{"uuid":"pipeline-a","name":"Chat A","config":{"token":"pipeline-secret"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	updated := run(t, configPath, env, "", "pipeline", "apply", "--file", updatePath)
	requireSuccess(t, updated)
	if got := strings.Join(writes, "|"); got != "POST /api/v1/pipelines Chat A|PUT /api/v1/pipelines/pipeline-a Chat A|PUT /api/v1/pipelines/pipeline-a Chat A" {
		t.Fatalf("pipeline writes = %s", got)
	}

	writes = nil
	failNextUpdate = true
	partial := run(t, configPath, env, "", "pipeline", "apply", "--file", createPath)
	if partial.code == 0 || partial.data["error"].(map[string]any)["type"] != "partial_write" {
		t.Fatalf("partial apply was not reported: %s", partial.out)
	}
	if data := partial.data["data"].(map[string]any); data["uuid"] != "pipeline-a" || data["phase"] != "created" {
		t.Fatalf("partial apply lost recovery identity: %s", partial.out)
	}
}

func TestWriteBodyAndAPIKeyCannotShareStdin(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	result := run(t, configPath, nil, "secret", "--api-key-stdin", "pipeline", "apply", "--file", "-")
	if result.code != 2 || result.data["error"].(map[string]any)["type"] != "input" {
		t.Fatalf("shared stdin was not rejected: %s", result.out)
	}
}

func TestBotAndPipelineWritesRejectIgnoredPayload(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		body string
	}{
		{"bot create", []string{"bot", "create", "--file", "-"}, `{"name":"new","adapter":"http_bot","adapter_config":{"port":5300,"token":"never-log-this"},"enable":false}`},
		{"bot update", []string{"bot", "update", "resource-a", "--file", "-"}, `{"adapter_config":{"port":5300,"token":"never-log-this"},"enable":false}`},
		{"pipeline create", []string{"pipeline", "apply", "--file", "-"}, `{"name":"new","config":{"temperature":0.5,"token":"never-log-this"}}`},
		{"pipeline update", []string{"pipeline", "apply", "--file", "-"}, `{"uuid":"resource-a","config":{"temperature":0.5,"token":"never-log-this"}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/system/context":
					fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.manage","resource.view"]}}`)
				case "/api/v1/system/capabilities":
					fmt.Fprint(w, `{"code":0,"data":{"schema_version":1,"operations":{"bot.get":{"supported":true},"bot.create":{"supported":true},"bot.update":{"supported":true},"pipeline.get":{"supported":true},"pipeline.create":{"supported":true},"pipeline.update":{"supported":true}}}}`)
				default:
					if r.Method == http.MethodGet {
						fmt.Fprint(w, `{"code":0,"data":{"bot":{"uuid":"resource-a","name":"old","adapter":"http_bot","enable":true,"adapter_config":{"port":5000,"token":"never-log-this"}},"pipeline":{"uuid":"resource-a","name":"old","config":{"temperature":0.7,"token":"never-log-this"}}}}`)
					} else {
						fmt.Fprint(w, `{"code":0,"data":{"uuid":"resource-a"}}`)
					}
				}
			}))
			defer server.Close()
			configPath := filepath.Join(t.TempDir(), "config.yaml")
			configureWriteContext(t, configPath, server.URL, "WRITE_KEY")
			got := run(t, configPath, map[string]string{"WRITE_KEY": "test-key"}, test.body, test.args...)
			if got.code == 0 || got.data["error"].(map[string]any)["type"] != "verification_failed" || got.data["data"].(map[string]any)["verified"] != false {
				t.Fatalf("ignored write accepted: %s", got.out)
			}
			if strings.Contains(got.out, "never-log-this") {
				t.Fatal("verification leaked a credential")
			}
		})
	}
}

func TestPipelineCopyVerifiesCopiedSettings(t *testing.T) {
	const oldPrefs = `{"enable_all_plugins":false,"plugins":[{"author":"local","name":"calendar"}]}`
	const defaulted = `{"enable_all_plugins":false,"plugins":[{"author":"local","name":"calendar"}],"enable_all_skills":true,"skills":[],"workspace_operations":[],"allow_reminders":true}`
	for _, tc := range []struct {
		name, sourcePrefs, copiedPrefs string
		wantOK                         bool
	}{
		{"matched", "", "", true},
		{"ignored config", "", "", false},
		{"same identity", "", "", false},
		{"older Core preserves preferences", oldPrefs, oldPrefs, true},
		{"Core adds defaults", oldPrefs, defaulted, true},
		{"Core adds some defaults", "{}", `{"skills":[],"enable_all_skills":true}`, true},
		{"Core expands sparse preferences", `{"enable_all_plugins":false}`, `{"enable_all_plugins":false,"enable_all_mcp_servers":true,"mcp_resource_agent_read_enabled":true,"plugins":[],"mcp_servers":[],"mcp_resources":[],"allowed_platform_tools":[]}`, true},
		{"disabled preference lost", `{"enable_all_plugins":false}`, `{"enable_all_plugins":true}`, false},
		{"plugin selection lost", oldPrefs, `{"enable_all_plugins":false,"plugins":[]}`, false},
		{"extra nondefault preference", "{}", `{"skills":["extra"]}`, false},
		{"extra disabled preference", "{}", `{"allow_reminders":false}`, false},
		{"wrong default type", "{}", `{"skills":null}`, false},
		{"extra unknown preference", "{}", `{"future_preference":true}`, false},
		{"malformed source", "null", `{"skills":[]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/system/context":
					fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.manage","resource.view"]}}`)
				case "/api/v1/system/capabilities":
					fmt.Fprint(w, `{"code":0,"data":{"schema_version":1,"operations":{"pipeline.get":{"supported":true},"pipeline.copy":{"supported":true}}}}`)
				case "/api/v1/pipelines/source/copy":
					if r.Method != http.MethodPost {
						t.Errorf("copy method = %s", r.Method)
					}
					writes.Add(1)
					id := "copied"
					if tc.name == "same identity" {
						id = "source"
					}
					fmt.Fprintf(w, `{"code":0,"data":{"uuid":%q}}`, id)
				default:
					id, limit, prefs := "source", 2, tc.sourcePrefs
					if r.URL.Path == "/api/v1/pipelines/copied" {
						id, prefs = "copied", tc.copiedPrefs
						if tc.name == "ignored config" {
							limit = 3
						}
					}
					pipeline := map[string]any{"uuid": id, "description": "source description", "config": map[string]int{"limit": limit}}
					if prefs != "" {
						pipeline["extensions_preferences"] = json.RawMessage(prefs)
					}
					json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"pipeline": pipeline}})
				}
			}))
			defer server.Close()
			configPath := filepath.Join(t.TempDir(), "config.yaml")
			configureWriteContext(t, configPath, server.URL, "COPY_KEY")
			got := run(t, configPath, map[string]string{"COPY_KEY": "test-key"}, "", "pipeline", "copy", "source")
			if writes.Load() != 1 {
				t.Fatalf("copy submitted %d times", writes.Load())
			}
			if tc.wantOK {
				requireSuccess(t, got)
				data := got.data["data"].(map[string]any)
				if data["uuid"] != "copied" || data["verified"] != true || data["verification"].(map[string]any)["scope"] != "copied_fields" {
					t.Fatalf("copy scope missing: %s", got.out)
				}
			} else if got.code == 0 || got.data["error"].(map[string]any)["type"] != "verification_failed" {
				t.Fatalf("bad copy accepted: %s", got.out)
			}
		})
	}
}

func TestKnowledgeBaseIngestAndTaskGetCommands(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	filePath := filepath.Join(t.TempDir(), "document.txt")
	if err := os.WriteFile(filePath, []byte("document"), 0o600); err != nil {
		t.Fatal(err)
	}
	var uploads, submissions int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/system/context":
			fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.manage","resource.view"]}}`)
		case "/api/v1/system/capabilities":
			fmt.Fprint(w, `{"code":0,"data":{"schema_version":1,"operations":{"knowledge_base.file.store":{"supported":true},"knowledge_base.get":{"supported":true},"file.document.upload":{"supported":true},"task.get":{"supported":true}}}}`)
		case "/api/v1/knowledge/bases/kb-a":
			fmt.Fprint(w, `{"code":0,"data":{"base":{"uuid":"kb-a","name":"KB"}}}`)
		case "/api/v1/files/documents":
			uploads++
			fmt.Fprint(w, `{"code":0,"data":{"file_id":"file-a","artifact_id":"art_original"}}`)
		case "/api/v1/knowledge/bases/kb-a/files":
			submissions++
			fmt.Fprint(w, `{"code":0,"data":{"task_id":17}}`)
		case "/api/v1/system/tasks/17":
			fmt.Fprint(w, `{"code":0,"data":{"id":17,"task_type":"user","kind":"knowledge-operation","status":"succeeded","error":null,"result":null,"created_at":1.0}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"code":404,"data":null}`)
		}
	}))
	defer server.Close()

	configureWriteContext(t, configPath, server.URL, "KB_KEY")
	env := map[string]string{"KB_KEY": "secret"}
	dryRun := run(t, configPath, env, "", "knowledge-base", "ingest", "kb-a", "--file", filePath, "--dry-run")
	requireSuccess(t, dryRun)
	if data := dryRun.data["data"].(map[string]any); data["server_write"] != false || data["business_validation"] != "not_run" {
		t.Fatalf("dry-run output = %s", dryRun.out)
	}
	if uploads != 0 || submissions != 0 {
		t.Fatalf("dry-run wrote data: upload/submission calls = %d/%d", uploads, submissions)
	}
	invalidFlags := run(t, configPath, env, "", "knowledge-base", "ingest", "kb-a", "--file", filePath, "--dry-run", "--wait")
	if invalidFlags.code != 2 || invalidFlags.data["error"].(map[string]any)["type"] != "input" {
		t.Fatalf("dry-run with wait was not rejected: %s", invalidFlags.out)
	}
	ingested := run(
		t, configPath, env, "", "knowledge-base", "ingest", "kb-a", "--file", filePath,
		"--wait", "--poll-interval", "1ms", "--wait-timeout", "1s",
	)
	requireSuccess(t, ingested)
	if data := ingested.data["data"].(map[string]any); data["step"] != "completed" || data["file_id"] != "file-a" || data["artifact_id"] != "art_original" || data["task_id"] != "17" {
		t.Fatalf("ingest output = %s", ingested.out)
	}
	if uploads != 1 || submissions != 1 {
		t.Fatalf("upload/submission calls = %d/%d", uploads, submissions)
	}

	task := run(t, configPath, env, "", "task", "get", "17")
	requireSuccess(t, task)
	taskData := task.data["data"].(map[string]any)["task"].(map[string]any)
	if taskData["id"] != float64(17) || taskData["status"] != "succeeded" {
		t.Fatalf("task output = %s", task.out)
	}
}

func TestKnowledgeArtifactIngest(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.yaml")
	var submissions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/system/context":
			fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.manage","resource.view"]}}`)
		case "GET /api/v1/system/capabilities":
			fmt.Fprint(w, capabilitiesJSON("knowledge_base.get", "task.get"))
		case "GET /api/v1/knowledge/bases/kb-a":
			fmt.Fprint(w, `{"code":0,"data":{"base":{"uuid":"kb-a","name":"KB"}}}`)
		case "OPTIONS /api/v1/knowledge/bases/kb-a/files/artifact":
			w.Header().Set("Allow", "POST, OPTIONS")
		case "GET /api/v1/artifacts/artifact-a":
			fmt.Fprint(w, `{"code":0,"data":{"id":"artifact-a","name":"guide.md","source":"upload"}}`)
		case "GET /api/v1/artifacts/zip":
			fmt.Fprint(w, `{"code":0,"data":{"id":"zip","name":"documents.ZIP","source":"upload"}}`)
		case "POST /api/v1/knowledge/bases/kb-a/files/artifact":
			submissions.Add(1)
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("invalid submission: %v", err)
			}
			switch body["artifact_id"] {
			case "artifact-a":
				if len(body) != 2 || body["parser_plugin_id"] != "parser-a" {
					t.Errorf("unexpected submission body: %v", body)
				}
				fmt.Fprint(w, `{"code":0,"data":{"task_id":17}}`)
			case "private":
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"code":"permission_denied","data":null}`)
			case "unknown":
				fmt.Fprint(w, `{"code":0,"data":{}}`)
			default:
				t.Errorf("unexpected artifact: %v", body)
			}
		case "GET /api/v1/system/tasks/17":
			fmt.Fprint(w, `{"code":0,"data":{"id":17,"task_type":"user","kind":"knowledge-operation","status":"succeeded","created_at":1.0}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	configureWriteContext(t, config, server.URL, "ARTIFACT_KEY")
	ingest := func(id string, flags ...string) execution {
		args := append([]string{"knowledge-base", "ingest", "kb-a", "--artifact", id}, flags...)
		return run(t, config, map[string]string{"ARTIFACT_KEY": "artifact-credential"}, "", args...)
	}
	for _, flags := range [][]string{{"--file", "some.md"}, {"--dir", "."}, {"--journal", "j"}, {"--resume"}} {
		if got := ingest("artifact-a", flags...); got.code != 2 {
			t.Fatalf("expected input error for %v: %s", flags, got.out)
		}
	}
	if got := ingest("art_artifact-credential", "--dry-run"); got.code != 2 || strings.Contains(got.out, "artifact-credential") {
		t.Fatal("artifact IDs containing the connection credential must be rejected before lookup")
	}
	dryRun := ingest("artifact-a", "--dry-run")
	requireSuccess(t, dryRun)
	if data := dryRun.data["data"].(map[string]any); data["server_write"] != false || data["name"] != "guide.md" {
		t.Fatalf("dry run: %s", dryRun.out)
	}
	if got := ingest("zip", "--dry-run"); got.code != 2 || submissions.Load() != 0 {
		t.Fatalf("unexpected zip dry run: %s", got.out)
	}
	completed := ingest("artifact-a", "--wait", "--parser-plugin-id", "parser-a")
	requireSuccess(t, completed)
	if data := completed.data["data"].(map[string]any); data["artifact_id"] != "artifact-a" || data["task_id"] != "17" || data["step"] != "completed" {
		t.Fatalf("completed submission: %s", completed.out)
	}
	for id, want := range map[string]any{"private": false, "unknown": "unknown"} {
		got := ingest(id)
		if got.code == 0 || got.data["data"].(map[string]any)["submitted"] != want {
			t.Fatalf("unexpected %s outcome: %s", id, got.out)
		}
	}
	if submissions.Load() != 3 {
		t.Fatalf("made %d submissions, want 3", submissions.Load())
	}
}

func TestKnowledgeJournalCLIFlagsAndResume(t *testing.T) {
	directory := t.TempDir()
	configPath := filepath.Join(directory, "config.yaml")
	filePath := filepath.Join(directory, "document.txt")
	journalPath := filepath.Join(directory, "progress.json")
	if err := os.WriteFile(filePath, []byte("document"), 0o600); err != nil {
		t.Fatal(err)
	}
	var uploads, submissions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/v1/system/context":
			fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.manage","resource.view"]}}`)
		case "/api/v1/system/capabilities":
			// Journal waiting requires document reads, with no task.get capability.
			fmt.Fprint(w, capabilitiesJSON("knowledge_base.file.store", "knowledge_base.get", "file.document.upload", "knowledge_base.file.list"))
		case "/api/v1/knowledge/bases/kb-a":
			fmt.Fprint(w, `{"code":0,"data":{"base":{"uuid":"kb-a","name":"KB"}}}`)
		case "/api/v1/files/documents":
			uploads.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"file_id":"upload-a","artifact_id":"art_original"}}`)
		case "/api/v1/knowledge/bases/kb-a/files":
			if request.Method == http.MethodGet {
				fmt.Fprint(w, `{"code":0,"data":{"files":[{"uuid":"document-a","file_name":"upload-a","kb_id":"kb-a","workspace_uuid":"workspace-a","status":"completed"}]}}`)
				return
			}
			submissions.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"task_id":1}}`)
		default:
			t.Errorf("unexpected journal request %s", request.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	configureWriteContext(t, configPath, server.URL, "JOURNAL_KEY")
	env := map[string]string{"JOURNAL_KEY": "journal-credential"}
	args := []string{"knowledge-base", "ingest", "kb-a", "--file", filePath, "--journal", journalPath, "--wait"}
	for _, resume := range []bool{false, true} {
		call := append([]string(nil), args...)
		if resume {
			call = append(call, "--resume")
		}
		got := run(t, configPath, env, "", call...)
		requireSuccess(t, got)
		data := got.data["data"].(map[string]any)
		row := data["files"].([]any)[0].(map[string]any)
		if data["resumed"] != resume || data["journal"] != journalPath || row["phase"] != "completed" || row["document_uuid"] != "document-a" || row["file_id"] != "upload-a" || row["artifact_id"] != "art_original" {
			t.Fatalf("journal output=%s", got.out)
		}
	}
	if uploads.Load() != 1 || submissions.Load() != 1 {
		t.Fatalf("CLI resume repeated writes: %d/%d", uploads.Load(), submissions.Load())
	}
	missingJournal := run(t, configPath, env, "", "knowledge-base", "ingest", "kb-a", "--file", filePath, "--resume")
	if missingJournal.code != 2 || uploads.Load() != 1 {
		t.Fatalf("--resume accepted without --journal: %s", missingJournal.out)
	}
}

func TestKnowledgeBatchIngestDirectoryAndRepeatedFileFlags(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	for _, name := range []string{"comma,name.txt", "second.md", "nested/third.txt", ".env"} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var uploads, submissions, identities atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-API-Key") != "batch-key" {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"code":401,"data":null}`)
			return
		}
		switch request.URL.Path {
		case "/api/v1/system/context":
			identities.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.manage","resource.view"]}}`)
		case "/api/v1/system/capabilities":
			fmt.Fprint(w, `{"code":0,"data":{"schema_version":1,"operations":{"knowledge_base.file.store":{"supported":true},"knowledge_base.get":{"supported":true},"file.document.upload":{"supported":true},"task.get":{"supported":true}}}}`)
		case "/api/v1/knowledge/bases/kb-a":
			fmt.Fprint(w, `{"code":0,"data":{"base":{"uuid":"kb-a","name":"KB"}}}`)
		case "/api/v1/files/documents":
			file, header, err := request.FormFile("file")
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			_ = file.Close()
			if header.Filename != "comma,name.txt" && header.Filename != "second.md" && header.Filename != "third.txt" {
				t.Errorf("unexpected file: %s", header.Filename)
			}
			id := uploads.Add(1)
			fmt.Fprintf(w, `{"code":0,"data":{"file_id":"file-%d","artifact_id":"art_original-%d"}}`, id, id)
		case "/api/v1/knowledge/bases/kb-a/files":
			var body map[string]any
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil || body["parser_plugin_id"] != "parser-a" {
				t.Errorf("body=%v err=%v", body, err)
			}
			fmt.Fprintf(w, `{"code":0,"data":{"task_id":%d}}`, submissions.Add(1))
		default:
			if strings.HasPrefix(request.URL.Path, "/api/v1/system/tasks/") {
				fmt.Fprintf(w, `{"code":0,"data":{"id":%s,"task_type":"user","kind":"knowledge-operation","status":"succeeded","error":null,"result":null,"created_at":1}}`, strings.TrimPrefix(request.URL.Path, "/api/v1/system/tasks/"))
				return
			}
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	configureWriteContext(t, configPath, server.URL, "BATCH_KEY")
	env := map[string]string{"BATCH_KEY": "batch-key"}
	dry := run(t, configPath, env, "", "knowledge-base", "ingest", "kb-a", "--dir", dir, "--dry-run")
	requireSuccess(t, dry)
	if data := dry.data["data"].(map[string]any); data["batch"] != true || len(data["files"].([]any)) != 3 || uploads.Load() != 0 {
		t.Fatalf("dry-run did not plan directory without writes: %s", dry.out)
	}
	first, second := filepath.Join(dir, "comma,name.txt"), filepath.Join(dir, "second.md")
	repeated := run(t, configPath, env, "batch-key\n", "knowledge-base", "ingest", "kb-a", "--file", first, "--file", second, "--file", first, "--parser-plugin-id", "parser-a", "--api-key-stdin")
	requireSuccess(t, repeated)
	if data := repeated.data["data"].(map[string]any); len(data["files"].([]any)) != 2 || data["summary"].(map[string]any)["submitted"] != float64(2) || uploads.Load() != 2 {
		t.Fatalf("repeated --file did not preserve comma or deduplicate: %s", repeated.out)
	}
	waited := run(t, configPath, env, "", "knowledge-base", "ingest", "kb-a", "--dir", dir, "--parser-plugin-id", "parser-a", "--wait", "--wait-timeout", "1s")
	requireSuccess(t, waited)
	for _, got := range []execution{repeated, waited} {
		for _, item := range got.data["data"].(map[string]any)["files"].([]any) {
			row := item.(map[string]any)
			if row["artifact_id"] != "art_original-"+strings.TrimPrefix(row["file_id"].(string), "file-") {
				t.Fatalf("receipt/input mismatch: %s", got.out)
			}
		}
	}
	if data := waited.data["data"].(map[string]any); data["summary"].(map[string]any)["completed"] != float64(3) || uploads.Load() != 5 || submissions.Load() != 5 || identities.Load() != 3 {
		t.Fatalf("directory did not wait for every file: %s", waited.out)
	}
	invalid := run(t, configPath, env, "", "knowledge-base", "ingest", "kb-a", "--file", first, "--file", filepath.Join(dir, "missing.txt"))
	if invalid.code != 2 || uploads.Load() != 5 || identities.Load() != 3 {
		t.Fatalf("invalid batch wrote data or queried the target: %s", invalid.out)
	}
}

func TestMCPConnectionChecksChooseSavedOrDraft(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	var requests, savedTests, draftTests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/api/v1/system/context":
			permissions := `["resource.manage","resource.view"]`
			if r.Header.Get("X-API-Key") == "manage-only" {
				permissions = `["resource.manage"]`
			}
			fmt.Fprintf(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key","permissions":%s}}`, permissions)
		case "/api/v1/system/capabilities":
			fmt.Fprint(w, `{"code":0,"data":{"schema_version":1,"operations":{"mcp_server.get":{"supported":true},"mcp_server.test":{"supported":true},"task.get":{"supported":true}}}}`)
		case "/api/v1/mcp/servers/healthy", "/api/v1/mcp/servers/disabled":
			name := strings.TrimPrefix(r.URL.Path, "/api/v1/mcp/servers/")
			fmt.Fprintf(w, `{"code":0,"data":{"server":{"uuid":"saved-id","name":%q,"enable":%t}}}`, name, name == "healthy")
		case "/api/v1/mcp/servers/healthy/test":
			savedTests.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"task_id":1}}`)
		case "/api/v1/mcp/servers/_/test":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			extra, _ := body["extra_args"].(map[string]any)
			if body["name"] != "candidate" || body["mode"] != "remote" || body["enable"] != true || body["uuid"] != nil ||
				body["workspace_uuid"] != nil || extra["url"] != "https://test.invalid/candidate" {
				t.Error("temporary probe did not use the isolated draft configuration")
			}
			draftTests.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"task_id":2}}`)
		case "/api/v1/system/tasks/1", "/api/v1/system/tasks/2":
			id, status, detail := "1", "succeeded", "null"
			if strings.HasSuffix(r.URL.Path, "/2") {
				id, status, detail = "2", "failed", `{"type":"connect_failed","message":"connection failed"}`
			}
			fmt.Fprintf(w, `{"code":0,"data":{"id":%s,"task_type":"user","kind":"mcp-operation","status":"%s","error":%s,"result":null,"created_at":1}}`, id, status, detail)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	configureWriteContext(t, path, server.URL, "MCP_KEY")
	env := map[string]string{"MCP_KEY": "probe-credential"}
	const draft = `{"name":"candidate","mode":"remote","enable":false,"uuid":"old-id","workspace_uuid":"old-workspace","extra_args":{"url":"https://test.invalid/candidate","headers":{"Authorization":"draft-private"}}}`
	for _, args := range [][]string{{}, {"_"}, {"healthy", "--file", "-"}, {"--file", "-", "--api-key-stdin"}} {
		r := run(t, path, env, draft, append([]string{"mcp-server", "test"}, args...)...)
		if r.code != 2 || requests.Load() != 0 || strings.Contains(r.out, "draft-private") {
			t.Fatalf("invalid inputs contacted Core: %v %s", args, r.out)
		}
	}
	for _, input := range []string{`{"name":"candidate"}`, `{"name":"candidate","mode":"remote","extra_args":"invalid"}`} {
		r := run(t, path, env, input, "mcp-server", "test", "_", "--file", "-", "--dry-run")
		if r.code != 2 || requests.Load() != 0 {
			t.Fatalf("incomplete draft passed preflight: %s", r.out)
		}
	}
	for _, args := range [][]string{{"healthy"}, {"healthy", "--file", "-"}} {
		r := run(t, path, env, "{}", append([]string{"mcp-server", "test", "--wait"}, args...)...)
		requireSuccess(t, r)
		if r.data["data"].(map[string]any)["test_target"] != "saved" {
			t.Fatal("saved probe lost its target")
		}
	}
	if r := run(t, path, env, "", "mcp-server", "test", "disabled", "--wait"); r.code != 6 || savedTests.Load() != 2 {
		t.Fatalf("disabled saved connection reported success: %s", r.out)
	}
	r := run(t, path, env, draft, "mcp-server", "test", "--file", "-", "--dry-run")
	requireSuccess(t, r)
	if r.data["data"].(map[string]any)["test_target"] != "draft" || draftTests.Load() != 0 || strings.Contains(r.out, "draft-private") {
		t.Fatalf("draft preview ran a probe or exposed the input: %s", r.out)
	}
	for _, args := range [][]string{{"--file", "-"}, {"_", "--file", "-"}} {
		r := run(t, path, env, draft, append([]string{"mcp-server", "test", "--wait"}, args...)...)
		if r.code == 0 || r.data["error"].(map[string]any)["type"] != "task_failed" || r.data["data"].(map[string]any)["test_target"] != "draft" || strings.Contains(r.out, "draft-private") {
			t.Fatalf("wrong draft connection outcome: %s", r.out)
		}
	}
	if draftTests.Load() != 2 || savedTests.Load() != 2 {
		t.Fatal("a probe was rerouted or submitted twice")
	}

	manageOnly := map[string]string{"MCP_KEY": "manage-only"}
	requireSuccess(t, run(t, path, manageOnly, draft, "mcp-server", "test", "--file", "-", "--dry-run"))
	if draftTests.Load() != 2 {
		t.Fatal("draft preview submitted a task")
	}
	submitted := run(t, path, manageOnly, draft, "mcp-server", "test", "--file", "-")
	requireSuccess(t, submitted)
	if submitted.data["data"].(map[string]any)["task_id"] != "2" || draftTests.Load() != 3 {
		t.Fatalf("manage-only draft submission: %s", submitted.out)
	}
	for _, args := range [][]string{{"--file", "-", "--wait"}, {"healthy"}, {"healthy", "--dry-run"}} {
		r := run(t, path, manageOnly, draft, append([]string{"mcp-server", "test"}, args...)...)
		if r.code != 4 || draftTests.Load() != 3 || savedTests.Load() != 2 {
			t.Fatalf("expected missing read permission before submitting: %v: %s", args, r.out)
		}
	}
}

func TestExtensionCommandsCoverDryRunInstallAndAsyncTest(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	bodyPath := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(bodyPath, []byte(`{"owner":"demo","repo":"plugin","release_tag":"v1"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var pluginWrites, skillPreview, skillWrites, mcpWrites atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/system/context":
			fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.manage","resource.view"]}}`)
		case "/api/v1/system/capabilities":
			fmt.Fprint(w, `{"code":0,"data":{"schema_version":1,"operations":{"plugin.install.github":{"supported":true},"skill.install.github":{"supported":true},"mcp_server.get":{"supported":true},"mcp_server.test":{"supported":true},"task.get":{"supported":true}}}}`)
		case "/api/v1/plugins/install/github":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			expected := map[string]any{"owner": "demo", "repo": "plugin", "release_tag": "v1"}
			if body["source_type"] == "branch" {
				expected = map[string]any{"source_type": "branch", "owner": "team", "repo": "mono", "ref": "fix/issue-1", "source_subdir": "plugins/search"}
			}
			if r.Method != http.MethodPost || !reflect.DeepEqual(body, expected) {
				t.Errorf("plugin install request = %s %#v, want POST %#v", r.Method, body, expected)
			}
			pluginWrites.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"task_id":51}}`)
		case "/api/v1/skills/install/github/preview":
			skillPreview.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"skills":[{"name":"demo"}]}}`)
		case "/api/v1/skills/install/github":
			skillWrites.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"skills":[{"name":"demo"}]}}`)
		case "/api/v1/mcp/servers/saved":
			fmt.Fprint(w, `{"code":0,"data":{"server":{"uuid":"saved-id","name":"saved","type":"stdio"}}}`)
		case "/api/v1/mcp/servers/saved/test":
			mcpWrites.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"task_id":52}}`)
		case "/api/v1/system/tasks/51":
			fmt.Fprint(w, `{"code":0,"data":{"id":51,"task_type":"user","kind":"extension-operation","status":"succeeded","error":null,"result":null,"created_at":1}}`)
		case "/api/v1/system/tasks/52":
			fmt.Fprint(w, `{"code":0,"data":{"id":52,"task_type":"user","kind":"extension-operation","status":"succeeded","error":null,"result":null,"created_at":1}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"code":404,"data":null}`)
		}
	}))
	defer server.Close()
	configureWriteContext(t, configPath, server.URL, "EXT_KEY")
	env := map[string]string{"EXT_KEY": "secret"}

	dryRun := run(t, configPath, env, "", "plugin", "install", "github", "--file", bodyPath, "--dry-run")
	requireSuccess(t, dryRun)
	if pluginWrites.Load() != 0 || dryRun.data["data"].(map[string]any)["server_write"] != false {
		t.Fatalf("plugin dry-run wrote data: %s", dryRun.out)
	}
	installed := run(t, configPath, env, "", "plugin", "install", "github", "--file", bodyPath, "--wait", "--poll-interval", "1ms", "--wait-timeout", "1s")
	requireSuccess(t, installed)
	if pluginWrites.Load() != 1 || installed.data["data"].(map[string]any)["task_id"] != "51" {
		t.Fatalf("plugin install = %s", installed.out)
	}

	branchArgs := []string{"plugin", "install", "github", "team/mono", "--branch", "fix/issue-1", "--subdir", "plugins/search"}
	requireSuccess(t, run(t, configPath, env, "", append(branchArgs, "--dry-run")...))
	if pluginWrites.Load() != 1 {
		t.Fatal("branch dry-run submitted an install")
	}
	branchInstall := run(t, configPath, env, "", append(branchArgs, "--wait")...)
	requireSuccess(t, branchInstall)
	if pluginWrites.Load() != 2 || branchInstall.data["data"].(map[string]any)["task_id"] != "51" {
		t.Fatalf("branch install = %s", branchInstall.out)
	}

	skill := run(t, configPath, env, "", "skill", "install", "github", "--file", bodyPath, "--dry-run")
	requireSuccess(t, skill)
	if skillPreview.Load() != 1 || skillWrites.Load() != 0 {
		t.Fatalf("skill dry-run calls = preview:%d install:%d", skillPreview.Load(), skillWrites.Load())
	}

	mcpDryRun := run(t, configPath, env, "", "mcp-server", "test", "saved", "--dry-run")
	requireSuccess(t, mcpDryRun)
	if mcpWrites.Load() != 0 || mcpDryRun.data["data"].(map[string]any)["server"] == nil {
		t.Fatalf("MCP dry-run = %s", mcpDryRun.out)
	}
	mcp := run(t, configPath, env, "", "mcp-server", "test", "saved", "--wait", "--poll-interval", "1ms", "--wait-timeout", "1s")
	requireSuccess(t, mcp)
	if mcpWrites.Load() != 1 || mcp.data["data"].(map[string]any)["task_id"] != "52" {
		t.Fatalf("MCP test = %s", mcp.out)
	}
	steps, _ := installed.data["meta"].(map[string]any)["next_steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("plugin installation follow-ups = %v", steps)
	}
	argv := steps[0].(map[string]any)["argv"].([]any)
	if len(argv) < 4 || fmt.Sprint(argv[len(argv)-4:]) != "[--context production plugin list]" {
		t.Fatalf("expected a read-only follow-up in the installed Workspace: %v", argv)
	}
}

func TestGitHubPluginBranchRejectsInvalidInputsOffline(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "empty.yaml")
	for _, args := range [][]string{
		{}, {"team/plugin"}, {"--branch", "main"}, {"team/plugin", "--branch", " "},
		{"https://github.com/team/plugin", "--branch", "main"}, {"team/..", "--branch", "a"},
		{"team/plugin", "--branch", "a", "--subdir", "../outside"},
		{"team/plugin", "--branch", "a", "--file", "-"}, {"--file", "-", "--subdir", "plugin"},
	} {
		got := run(t, configPath, nil, "", append([]string{"plugin", "install", "github"}, args...)...)
		if got.code != 2 {
			t.Errorf("args %q: want input error, got %d %s", args, got.code, got.out)
		}
	}
}

func configureWriteContext(t *testing.T, configPath, endpoint, envName string) {
	t.Helper()
	requireSuccess(t, run(t, configPath, nil, "", "context", "add", "production", "--endpoint", endpoint, "--api-key-env", envName, "--expect-workspace", "workspace-a"))
	requireSuccess(t, run(t, configPath, nil, "", "context", "use", "production"))
}

func readJSONName(t *testing.T, request *http.Request) string {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	name, _ := body["name"].(string)
	return name
}
