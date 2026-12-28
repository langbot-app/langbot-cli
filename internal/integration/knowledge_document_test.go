package integration_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestKnowledgeDocumentLifecycle(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.yaml")
	var revisions []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/system/context":
			fmt.Fprint(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":"workspace-a","api_key_id":"key-a","permissions":["resource.manage","resource.view"]}}`)
			return
		case "/api/v1/system/capabilities":
			fmt.Fprint(w, capabilitiesJSON("operation.invoke"))
			return
		}
		var body struct {
			KB       string `json:"kb_uuid"`
			File     string `json:"file_id"`
			Version  int    `json:"version"`
			Expected int    `json:"expected_version"`
			Name     string
			Markdown string
			Old      string `json:"old_text"`
			New      string `json:"new_text"`
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/operations/knowledge.document.")
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body.KB != "kb" || (id != "create" && body.File != "f") || (r.Header.Get("X-LangBot-Client-Command") != "knowledge-base.document."+id && !(id == "get" && r.Header.Get("X-LangBot-Client-Command") == "knowledge-base.document.edit")) {
			t.Errorf("invalid %s %v", r.URL.Path, body)
			w.WriteHeader(400)
			return
		}
		if id == "save" || id == "edit" || id == "restore" {
			if body.Expected != len(revisions) {
				t.Errorf("unexpected version %d", body.Expected)
				w.WriteHeader(409)
				return
			}
		}
		switch id {
		case "create":
			if body.Name != "faq.md" || body.Markdown != "# faq\nold\n" || body.File != "" {
				t.Error(body)
			}
			revisions = append(revisions, body.Markdown)
		case "save":
			revisions = append(revisions, body.Markdown)
		case "edit":
			if body.Markdown != "" || body.Old != "old" || body.New != "new" {
				t.Error(body)
			}
			revisions = append(revisions, strings.Replace(revisions[len(revisions)-1], body.Old, body.New, 1))
		case "restore":
			revisions = append(revisions, revisions[body.Version-1])
		case "get":
		case "versions":
			fmt.Fprint(w, `{"code":0,"data":{"versions":[{"version":2},{"version":1}]}}`)
			return
		case "version":
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"version": body.Version, "markdown": revisions[body.Version-1]}})
			return
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(400)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"file_id": "f", "version": len(revisions), "markdown": revisions[len(revisions)-1]}})
	}))
	defer server.Close()
	configureWriteContext(t, config, server.URL, "FEATURE_KEY")
	for _, tc := range []struct {
		args, input string
		wantVersion int
		wantMD      string
	}{
		{"create kb --name faq.md --file - --yes", "# faq\nold\n", 1, ""},
		{"get kb f", "", 1, "# faq\nold\n"},
		{"edit kb f --expected-version 1 --file - --dry-run", `{"old_text":"old","new_text":"new"}`, 1, ""},
		{"edit kb f --expected-version 1 --file - --yes", `{"old_text":"old","new_text":"new"}`, 2, ""},
		{"get kb f", "", 2, "# faq\nnew\n"},
		{"versions kb f", "", 0, ""},
		{"version kb f 1", "", 1, "# faq\nold\n"},
		{"save kb f --expected-version 2 --file - --yes", "complete replacement", 3, ""},
		{"restore kb f 1 --expected-version 3 --yes", "", 4, ""},
		{"get kb f", "", 4, "# faq\nold\n"},
	} {
		got := run(t, config, map[string]string{"FEATURE_KEY": "connection-secret"}, tc.input, strings.Fields("kb document "+tc.args)...)
		if got.code != 0 {
			t.Fatalf("%s: %s", tc.args, got.out)
		}
		data := got.data["data"].(map[string]any)
		if tc.wantVersion == 0 {
			if len(data["versions"].([]any)) != 2 {
				t.Fatal(data)
			}
			continue
		}
		md, _ := data["markdown"].(string)
		if data["version"] != float64(tc.wantVersion) || md != tc.wantMD {
			t.Fatalf("%s: %v", tc.args, data)
		}
	}
}

func TestKnowledgeDocumentLargeRevisions(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.yaml")
	// Go's default JSON encoder expands each '<' to six bytes. A legal 4 MiB
	// document must fit Core's 10 MiB request limit even with lots of HTML.
	large := strings.Repeat("<", 4<<20)
	edit := strings.Repeat("字", 400000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/system/context":
			fmt.Fprint(w, "{\"code\":0,\"data\":{\"instance_uuid\":\"instance-a\",\"workspace_uuid\":\"workspace-a\",\"api_key_id\":\"key-a\",\"permissions\":[\"resource.manage\",\"resource.view\"]}}")
			return
		case "/api/v1/system/capabilities":
			fmt.Fprint(w, capabilitiesJSON("operation.invoke"))
			return
		}
		var request map[string]any
		if r.ContentLength > 10<<20 || json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("invalid document request")
			w.WriteHeader(400)
			return
		}
		revision := map[string]any{"file_id": "f", "version": 2}
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		switch strings.TrimPrefix(r.URL.Path, "/api/v1/operations/knowledge.document.") {
		case "create", "save":
			if request["markdown"] != large {
				t.Error("incorrect Markdown payload")
			}
			if request["expected_version"] == nil {
				revision["version"] = 1
			}
			revision["markdown"] = large
		case "get", "version":
			revision["markdown"] = edit
		case "edit":
			if request["new_text"] != edit {
				t.Error("incorrect replacement text")
			}
		case "restore":
			enc.SetEscapeHTML(true)
			revision["markdown"] = large
		default:
			t.Errorf("unexpected operation: %s", r.URL.Path)
		}
		_ = enc.Encode(map[string]any{"code": 0, "data": revision})
	}))
	defer server.Close()
	configureWriteContext(t, config, server.URL, "FEATURE_KEY")
	for _, tc := range []struct{ args, input, wantMD string }{
		{"create kb --name large.md --file - --yes", large, ""},
		{"save kb f --expected-version 1 --file - --yes", large, ""},
		{"get kb f", "", edit},
		{"version kb f 2", "", edit},
		{"edit kb f --expected-version 1 --file - --yes", "{\"old_text\":\"old\",\"new_text\":\"" + edit + "\"}", ""},
		{"restore kb f 1 --expected-version 1 --yes", "", ""},
	} {
		got := run(t, config, map[string]string{"FEATURE_KEY": "connection-secret"}, tc.input, strings.Fields("kb document "+tc.args)...)
		data, _ := got.data["data"].(map[string]any)
		md, _ := data["markdown"].(string)
		if got.code != 0 || md != tc.wantMD {
			t.Errorf("%s: exit %d, markdown bytes %d", tc.args, got.code, len(md))
		}
	}
}
