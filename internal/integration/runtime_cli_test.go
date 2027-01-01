package integration_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRunBoundHTTPCommands(t *testing.T) {
	dir := t.TempDir()
	payload := bytes.Repeat([]byte("a"), (4<<20)+12)
	var calls atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer run-test" || r.Header.Get("X-API-Key") != "" {
			t.Error("expected only the run credential")
		}
		switch r.URL.Path {
		case "/core/api/v1/runtimes/runs/run-1/input.read":
			var req struct {
				Ref            string
				Offset, Length int
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Ref != "att-1" || req.Length != 0 || req.Offset > len(payload) {
				t.Error("invalid chunk request")
				return
			}
			w.Header().Set("X-File-Size", fmt.Sprint(len(payload)))
			_, _ = w.Write(payload[req.Offset:min(req.Offset+(4<<20), len(payload))])
		case "/core/api/v1/runtimes/runs/run-1/output.upload":
			body, _ := io.ReadAll(r.Body)
			if !bytes.Equal(payload, body) || r.URL.Query().Get("filename") != "report.bin" || r.URL.Query().Get("upload_id") != "stable" {
				t.Error("output changed")
			}
			fmt.Fprint(w, `{"file":{"id":"file-1"}}`)
		case "/core/api/v1/runtimes/runs/run-1/output.commit":
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"file_ids":["file-1","file-2"]}` {
				t.Error("unexpected output selection")
			}
			fmt.Fprint(w, `{"items":[{"artifact_id":"art_a"},{"artifact_id":"art_b"}]}`)
		case "/core/api/v1/runtimes/runs/run-1/reply.files":
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"file_ids":["file-1"]}` {
				t.Error("reply IDs changed")
			}
			fmt.Fprint(w, `{"accepted":true}`)
		case "/core/api/v1/runtimes/runs/run-1/knowledge.search":
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"query":"问"}` {
				t.Error("input changed")
			}
			fmt.Fprint(w, `{"items":["answer"]}`)
		case "/core/api/v1/runtimes/runs/run-1/tool.describe":
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"name":"lookup"}` {
				t.Errorf("wrong tool selection: %s", body)
			}
			fmt.Fprint(w, `{"name":"lookup","parameters":{"required":["query"]}}`)
		case "/core/api/v1/runtimes/runs/run-1/workspace.describe":
			body, _ := io.ReadAll(r.Body)
			if string(body) == `{"operation_id":"denied"}` {
				http.Error(w, "private operation details", http.StatusForbidden)
				return
			}
			if string(body) != `{"operation_id":"bot.get"}` {
				t.Errorf("wrong Workspace selection: %s", body)
			}
			fmt.Fprint(w, `{"id":"bot.get","input_schema":{"required":["bot_uuid"]}}`)
		case "/core/api/v1/runtimes/runs/run-1/resources.list":
			http.Error(w, "run-test", http.StatusForbidden)
		case "/core/api/v1/runtimes/runs/run-1/skill.list":
			http.Redirect(w, r, "/api/v1/system/context", http.StatusTemporaryRedirect)
		default:
			t.Errorf("access outside run: %s", r.URL.Path)
		}
	}))
	defer core.Close()
	env := map[string]string{"LBCTL_RUN_TOKEN": "run-test", "LBCTL_RUN_ID": "run-1", "LBCTL_RUN_URL": core.URL + "/core", "LBCTL_RUN_DIR": dir, "LANGBOT_API_KEY": "management-test"}
	invoke := func(stdin string, args ...string) execution {
		return run(t, "", env, stdin, append([]string{"run"}, args...)...)
	}
	requireSuccess(t, invoke("", "input", "read", "att-1", "--dest", "report.bin"))
	body, err := os.ReadFile(filepath.Join(dir, "report.bin"))
	if err != nil || !bytes.Equal(payload, body) {
		t.Fatal("incomplete input")
	}
	if invoke("", "input", "read", "att-1", "--dest", "report.bin").code == 0 {
		t.Fatal("overwrote file")
	}
	if invoke("", "output", "upload", "../other").code == 0 {
		t.Fatal("path escaped run")
	}
	report := invoke("", "output", "upload", "report.bin", "--upload-id", "stable")
	requireSuccess(t, report)
	if !strings.Contains(report.out, "file-1") {
		t.Fatalf("missing handle: %s", report.out)
	}
	if invoke("", "output", "commit").code == 0 {
		t.Fatal("publication needs explicit file IDs")
	}
	published := invoke("", "output", "commit", "file-1", "file-2")
	requireSuccess(t, published)
	if !strings.Contains(published.out, "art_b") {
		t.Fatal("missing publication receipt")
	}
	requireSuccess(t, invoke("", "reply", "files", "file-1"))
	requireSuccess(t, invoke(`{"query":"问"}`, "knowledge", "search", "--json", "-"))
	for _, tc := range []struct{ group, body, schema, field string }{
		{"tool", `{"name":"lookup"}`, "parameters", "query"},
		{"workspace", `{"operation_id":"bot.get"}`, "input_schema", "bot_uuid"},
	} {
		description := invoke(tc.body, tc.group, "describe", "--json", "-")
		requireSuccess(t, description)
		if !strings.Contains(description.out, tc.schema) || !strings.Contains(description.out, tc.field) {
			t.Errorf("missing schema: %s", description.out)
		}
	}
	if got := invoke("", "workspace", "describe", "--json", `{"operation_id":"denied"}`); got.code != 4 || strings.Contains(got.out, "private operation details") {
		t.Fatalf("unauthorized operation: %s", got.out)
	}
	for _, raw := range []string{`{}`, `{"name":"  "}`, `{"operation_id":"bot.get"}`, `{"name":"lookup","arguments":{}}`} {
		if got := invoke("", "tool", "describe", "--json", raw); got.code != 2 {
			t.Errorf("expected local argument rejection, got %d for %s", got.code, raw)
		}
	}
	if got := invoke("", "resources", "list"); got.code != 4 || strings.Contains(got.out, "run-test") {
		t.Fatalf("authorization: %s", got.out)
	}
	if got := invoke("", "skill", "list"); got.code == 0 {
		t.Fatal("followed redirect")
	}
	if got := calls.Load(); got != 11 {
		t.Fatalf("got %d requests", got)
	}
}

func TestReadRunResultPagesWithoutRepeatingToolCall(t *testing.T) {
	const original = `{"result":{"value":"佣金😀","next_cursor":"next"}}`
	var calls atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer run-test" || r.URL.Path != "/api/v1/runtimes/runs/current/result.read" {
			t.Error("unexpected operation or run")
		}
		var arg struct {
			Ref           string `json:"result_ref"`
			Offset, Limit int
		}
		if json.NewDecoder(r.Body).Decode(&arg) != nil || arg.Limit != 7 || arg.Offset != int(calls.Add(1)-1)*7 {
			t.Error("incorrect result pagination")
		}
		if arg.Ref != "current-result" {
			http.Error(w, "private result", http.StatusForbidden)
			return
		}
		data := []rune(original)
		end := min(len(data), arg.Offset+arg.Limit)
		var next any
		if end < len(data) {
			next = end
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"text": string(data[arg.Offset:end]), "next_offset": next})
	}))
	defer core.Close()
	env := map[string]string{"LBCTL_RUN_TOKEN": "run-test", "LBCTL_RUN_ID": "current", "LBCTL_RUN_URL": core.URL}
	read := func(ref string, offset int) execution {
		raw := fmt.Sprintf(`{"result_ref":%q,"limit":7,"offset":%d}`, ref, offset)
		return run(t, "", env, raw, "run", "result", "read", "--json", "-")
	}
	var restored strings.Builder
	for offset := 0; offset < len([]rune(original)); {
		page := read("current-result", offset)
		requireSuccess(t, page)
		data := page.data["data"].(map[string]any)
		restored.WriteString(data["text"].(string))
		if data["next_offset"] == nil {
			break
		}
		offset = int(data["next_offset"].(float64))
	}
	if restored.String() != original {
		t.Fatal("changed JSON or incomplete result")
	}
	calls.Store(0)
	if denied := read("other-run", 0); denied.code != 4 || strings.Contains(denied.out, "private result") {
		t.Errorf("cross-run denial: %s", denied.out)
	}
}
