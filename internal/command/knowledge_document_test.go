package command

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
