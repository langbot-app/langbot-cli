package command

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestKnowledgeDocumentValidation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !operationPreflight(w, r, true) {
			t.Errorf("unexpected operation %s", r.URL.Path)
		}
	}))
	defer server.Close()
	for _, tc := range []struct {
		args, input string
		code        int
	}{
		{"edit kb f --file - --yes", `{"old_text":"a","new_text":"b"}`, 2},
		{"edit kb f --file - --expected-version 1 --yes", `{"old_text":"a","new_text":"b","kb_uuid":"other"}`, 2},
		{"edit kb f --file - --expected-version 1 --yes", `{"old_text":" ","new_text":"b"}`, 2},
		{"save kb f --file - --expected-version 2", "markdown", 6},
		{"save kb f --file - --expected-version 2 --yes --api-key-stdin", "markdown", 2},
		{"restore kb f 0 --expected-version 3 --yes", "", 2},
		{"create kb --file - --yes", "markdown", 2},
		{"create kb --name test --file - --yes", "\xff", 2},
		{"save kb f --file - --expected-version 2 --yes", strings.Repeat("x", (4<<20)+1), 2},
	} {
		code, output := operationCLI(t, server, tc.input, strings.Fields("kb document "+tc.args)...)
		if code != tc.code {
			t.Errorf("%s: %d %s", tc.args, code, output)
		}
	}
}

func TestKnowledgeDocumentConflictDoesNotRetry(t *testing.T) {
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if operationPreflight(w, r, true) {
			return
		}
		if r.URL.Path == "/api/v1/operations/knowledge.document.get" {
			fmt.Fprint(w, `{"code":0,"data":{"file_id":"f","markdown":"aaa","version":3}}`)
			return
		}
		writes++
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"code":"knowledge_document_conflict","request_id":"req-1"}`)
	}))
	defer server.Close()
	for _, args := range []string{"--expected-version 2 --dry-run", "--expected-version 3 --dry-run", "--expected-version 3 --yes"} {
		code, out := operationCLI(t, server, `{"old_text":"aa","new_text":"b"}`, strings.Fields("kb document edit kb f --file - "+args)...)
		if code != 6 || !strings.Contains(out, "precondition") || (strings.Contains(args, "--yes") && !strings.Contains(out, "knowledge_document_conflict")) {
			t.Fatalf("%d %s", code, out)
		}
	}
	if writes != 1 {
		t.Fatalf("got %d writes", writes)
	}
}

func TestKnowledgeDocumentSchema(t *testing.T) {
	got := executeSchemaForTest(t, "schema", "--command", "knowledge-base document edit")
	var envelope schemaEnvelope
	if got.code != 0 || json.Unmarshal([]byte(got.output), &envelope) != nil || len(envelope.Data.Commands) != 1 {
		t.Fatal(got.output)
	}
	cmd := envelope.Data.Commands[0]
	if !cmd.Mutating || !cmd.SupportsDryRun || !cmd.RequiresYes || !cmd.RequiresWorkspaceBind || !hasFlag(cmd.Flags, "expected-version", "local", true) || !hasFlag(cmd.Flags, "file", "local", true) || len(cmd.InputConflicts) == 0 {
		t.Fatalf("%#v", cmd)
	}
}

func TestKnowledgeDocumentDeadlines(t *testing.T) {
	for _, tc := range []struct {
		args, input, env, saved string
		timeout                 time.Duration
	}{
		{"get kb f", "", "", "", 30 * time.Second},
		{"save kb f --expected-version 1 --file - --yes", "x", "", "", 21 * time.Minute},
		{"edit kb f --expected-version 1 --file - --yes", `{"old_text":"a","new_text":"b"}`, "", "", 21 * time.Minute},
		{"restore kb f 1 --expected-version 1 --yes", "", "", "", 21 * time.Minute},
		{"create kb --name test --file - --yes", "x", "", "", 21 * time.Minute},
		{"save kb f --expected-version 1 --file - --yes --timeout 30s", "x", "12s", "45s", 30 * time.Second},
		{"restore kb f 1 --expected-version 1 --yes --timeout 10m", "", "", "", 10 * time.Minute},
		{"restore kb f 1 --expected-version 1 --yes", "", "30s", "2m", 30 * time.Second},
		{"restore kb f 1 --expected-version 1 --yes", "", "", "30s", 30 * time.Second},
	} {
		calls := 0
		tr := operationTransport(func(r *http.Request) (*http.Response, error) {
			recorder := httptest.NewRecorder()
			want := 30 * time.Second
			if tc.env != "" || tc.saved != "" || strings.Contains(tc.args, "--timeout") {
				want = tc.timeout
			}
			if !operationPreflight(recorder, r, true) {
				calls++
				want = tc.timeout
				v := 2
				if strings.HasSuffix(r.URL.Path, ".create") {
					v = 1
				}
				fmt.Fprintf(recorder, "{\"code\":0,\"data\":{\"file_id\":\"f\",\"version\":%d}}", v)
			}
			until, ok := r.Context().Deadline()
			if remaining := time.Until(until); !ok || remaining < want-time.Second || remaining > want {
				t.Errorf("%s %s: got deadline in %v, want %v", tc.args, r.URL.Path, remaining, want)
			}
			return recorder.Result(), nil
		})
		path := filepath.Join(t.TempDir(), "config.yaml")
		cfg := fmt.Sprintf(`version: 1
current_context: test
contexts:
  test:
    endpoint: https://core.invalid
    expected_workspace_uuid: workspace
    credential: {type: env, name: TEST_KEY}
    timeout: %q
`, tc.saved)
		if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		args := append([]string{"--config", path, "-o", "json"}, strings.Fields("kb document "+tc.args)...)
		code := executeChinese(t.Context(), args, Dependencies{
			In: strings.NewReader(tc.input), Out: &out, Err: &out, Version: "test", Transport: tr,
			LookupEnv: func(name string) (string, bool) {
				if name == "LANGBOT_TIMEOUT" {
					return tc.env, tc.env != ""
				}
				return "test-secret", name == "TEST_KEY"
			},
		})
		if calls != 1 || code != 0 {
			t.Errorf("%s: calls=%d code=%d %s", tc.args, calls, code, out.String())
		}
	}
}
