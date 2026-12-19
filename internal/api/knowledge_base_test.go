package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/langbot-app/langbot-cli/internal/result"
)

func TestDocumentUploadRetainsOnlySafeOptionalArtifactReceipts(t *testing.T) {
	for _, member := range []bool{false, true} {
		for _, test := range []struct {
			name string
			id   any
			want string
		}{
			{"legacy", nil, ""}, {"valid", "art_original-a", "art_original-a"},
			{"number", 123, ""}, {"bool", true, ""}, {"object", map[string]any{"id": "art_a"}, ""},
			{"array", []string{"art_a"}, ""}, {"empty", "", ""}, {"space", " art_a ", ""},
			{"dot", ".", ""}, {"parent", "..", ""}, {"slash", "art/a", ""}, {"backslash", `art\a`, ""},
			{"query", "art?a", ""}, {"fragment", "art#a", ""}, {"control", "art\na", ""},
			{"unicode control", "art\u0085a", ""}, {"redacted", "art_***", ""},
			{"secret", "art_current-credential", ""}, {"too long", strings.Repeat("a", 65), ""},
		} {
			t.Run(fmt.Sprintf("member=%t/%s", member, test.name), func(t *testing.T) {
				var calls int
				client := Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
					calls++
					if request.Method != http.MethodPost || request.URL.Path != documentUploadPath {
						t.Fatalf("unexpected request %s %s", request.Method, request.URL.Path)
					}
					file, header, err := request.FormFile("file")
					if err != nil {
						t.Fatal(err)
					}
					content, err := io.ReadAll(file)
					_ = file.Close()
					if err != nil || string(content) != "document" || header.Filename != "guide.md" || len(request.MultipartForm.Value) != 0 || len(request.MultipartForm.File) != 1 {
						t.Fatalf("upload changed: name=%s content=%q form=%v err=%v", header.Filename, content, request.MultipartForm, err)
					}
					body, _ := json.Marshal(map[string]any{"code": 0, "data": map[string]any{"file_id": "upload-a", "artifact_id": test.id}})
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(body)))}, nil
				})}
				target := Target{Endpoint: "http://example.test", APIKey: "current-credential"}
				if member {
					target.UserToken, target.APIKey = target.APIKey, ""
				}
				receipt, err := client.UploadDocument(context.Background(), target, "guide.md", []byte("document"))
				if err != nil || receipt.FileID != "upload-a" || receipt.ArtifactID != test.want || calls != 1 {
					t.Fatalf("receipt=%+v err=%v calls=%d", receipt, err, calls)
				}
			})
		}
	}
}

func TestDocumentUploadArtifactDoesNotReplaceRequiredFileReceipt(t *testing.T) {
	for _, body := range []string{
		`{"code":0,"data":{"artifact_id":"art_a"}}`,
		`{"code":0,"data":{"file_id":"credential","artifact_id":"art_a"}}`,
	} {
		client := Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		receipt, err := client.UploadDocument(context.Background(), Target{Endpoint: "http://example.test", APIKey: "credential"}, "guide.md", []byte("document"))
		if result.AsError(err).Type != "result_unknown" || receipt != (DocumentUploadReceipt{}) {
			t.Fatalf("unconfirmed upload returned receipt=%+v err=%v", receipt, err)
		}
	}
}

func TestCheckKnowledgeArtifactRequiresPostAndMatchingMetadata(t *testing.T) {
	for _, test := range []struct {
		allow, id, source string
		wantOK            bool
	}{
		{"DELETE, OPTIONS", "artifact-a", "upload", false}, // Older Core matches /files/<file_id> instead.
		{"POST, OPTIONS", "other-artifact", "upload", false},
		{"POST, OPTIONS", "artifact-a", "tool_output", false},
		{"POST, OPTIONS", "artifact-a", "skill_resource", false},
		{"POST, OPTIONS", "artifact-a", "upload", true},
	} {
		client := Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.Method + " " + r.URL.Path {
			case "OPTIONS /api/v1/knowledge/bases/kb-a/files/artifact":
				return &http.Response{StatusCode: 200, Header: http.Header{"Allow": {test.allow}}, Body: http.NoBody}, nil
			case "GET /api/v1/artifacts/artifact-a":
				body := fmt.Sprintf(`{"code":0,"data":{"id":%q,"name":"guide.md","source":%q}}`, test.id, test.source)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			return nil, fmt.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		})}
		name, err := client.CheckKnowledgeArtifact(context.Background(), Target{Endpoint: "http://example.test"}, "kb-a", "artifact-a")
		if (err == nil) != test.wantOK || test.wantOK && name != "guide.md" {
			t.Fatalf("allow %q, id %q: name=%q, err=%v", test.allow, test.id, name, err)
		}
	}
}

func TestKnowledgeBaseReadMethodsUseContractPathsAndSafeProjection(t *testing.T) {
	var paths []string
	client := Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		paths = append(paths, request.URL.RequestURI())
		var body string
		switch request.URL.Path {
		case knowledgeBasesPath:
			body = `{"code":0,"data":{"bases":[{"uuid":"kb-a","name":"KB","knowledge_engine_plugin_id":"engine","retrieval_mode":"hybrid","retain_originals":false,"creation_settings":{"password":"secret"}}]}}`
		case knowledgeBasesPath + "/kb-a/files":
			body = `{"code":0,"data":{"files":[{"id":"file-a","name":"doc","value":"secret"}]}}`
		default:
			return nil, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	target := Target{Endpoint: "http://example.test", APIKey: "secret"}
	bases, err := client.KnowledgeBases(context.Background(), target)
	if err != nil || len(bases) != 1 || bases[0]["knowledge_engine_plugin_id"] != "engine" || bases[0]["retrieval_mode"] != "hybrid" || bases[0]["retain_originals"] != false {
		t.Fatalf("KnowledgeBases() = %#v, error = %v", bases, err)
	}
	if _, leaked := bases[0]["creation_settings"]; leaked {
		t.Fatal("KnowledgeBases() exposed creation settings")
	}
	files, err := client.KnowledgeBaseFiles(context.Background(), target, "kb-a")
	if err != nil || files[0].(map[string]any)["value"] != "***" {
		t.Fatalf("KnowledgeBaseFiles() = %#v, error = %v", files, err)
	}
	if len(paths) != 2 || paths[1] != knowledgeBasesPath+"/kb-a/files" {
		t.Fatalf("request paths = %#v", paths)
	}
}

func TestKnowledgeBaseWriteMethodsUseOnlyRegisteredPaths(t *testing.T) {
	var requests []string
	client := Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requests = append(requests, request.Method+" "+request.URL.RequestURI())
		body := `{"code":0,"data":null}`
		if request.Method == http.MethodPost {
			body = `{"code":0,"data":{"uuid":"kb-a"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	target := Target{Endpoint: "http://example.test", APIKey: "secret"}

	if result, err := client.KnowledgeBaseCreate(context.Background(), target, map[string]any{"name": "KB"}); err != nil || result.UUID != "kb-a" {
		t.Fatalf("KnowledgeBaseCreate() = %#v, error = %v", result, err)
	}
	if _, err := client.KnowledgeBaseUpdate(context.Background(), target, "kb-a", map[string]any{"name": "Updated"}); err != nil {
		t.Fatalf("KnowledgeBaseUpdate() error = %v", err)
	}
	if err := client.KnowledgeBaseFileDelete(context.Background(), target, "kb-a", "file-a"); err != nil {
		t.Fatalf("KnowledgeBaseFileDelete() error = %v", err)
	}
	if _, err := client.KnowledgeBaseDelete(context.Background(), target, "kb-a"); err != nil {
		t.Fatalf("KnowledgeBaseDelete() error = %v", err)
	}

	want := []string{
		"POST /api/v1/knowledge/bases",
		"PUT /api/v1/knowledge/bases/kb-a",
		"DELETE /api/v1/knowledge/bases/kb-a/files/file-a",
		"DELETE /api/v1/knowledge/bases/kb-a",
	}
	if strings.Join(requests, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %#v", requests)
	}
}
