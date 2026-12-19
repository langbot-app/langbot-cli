package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/langbot-app/langbot-cli/internal/result"
)

func TestLoginTOTPChallenge(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls++
		var body map[string]string
		json.NewDecoder(request.Body).Decode(&body)
		if calls == 1 {
			if request.URL.Path != "/api/v1/user/auth" || body["user"] != "local@example.test" || body["password"] != "password" {
				t.Error("invalid password request")
			}
			writer.WriteHeader(401)
			fmt.Fprint(writer, `{"code":"totp_required","data":{"challenge_token":"challenge-secret"}}`)
		} else {
			if request.URL.Path != "/api/v1/user/totp/verify" || body["challenge_token"] != "challenge-secret" || body["code"] != "123456" || body["password"] != "" {
				t.Error("invalid challenge request")
			}
			fmt.Fprint(writer, `{"code":0,"data":{"token":"session-secret"}}`)
		}
	}))
	defer server.Close()
	token, err := (Client{}).Login(context.Background(), Target{Endpoint: server.URL}, "local@example.test", "password", func() (string, error) { return "123456", nil })
	if err != nil || token != "session-secret" || calls != 2 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestLoginCloudPasswordDisabled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(403)
		fmt.Fprint(writer, `{"code":"password_login_disabled"}`)
	}))
	defer server.Close()
	_, err := (Client{}).Login(context.Background(), Target{Endpoint: server.URL}, "local@example.test", "password", nil)
	if err == nil || result.AsError(err).Type != "password_login_disabled" {
		t.Fatalf("%v", err)
	}
}

func TestMemberContextPreservesOptionalInstanceIdentity(t *testing.T) {
	for _, test := range []struct {
		name  string
		value any
		want  string
	}{
		{"current response", "instance-a", "instance-a"},
		{"legacy response", nil, ""},
		{"blank", " ", ""},
		{"wrong type", 12, ""},
		{"invalid segment", "instance/other", ""},
		{"redacted identity", "instance-member-token", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				calls++
				if request.URL.Path != "/api/v1/workspaces/current" || request.Header.Get("Authorization") != "Bearer member-token" || request.Header.Get("X-API-Key") != "" {
					t.Errorf("member identity request path=%s headers=%v", request.URL.Path, request.Header)
				}
				workspace := map[string]any{"uuid": "workspace-a"}
				if test.value != nil {
					workspace["instance_uuid"] = test.value
				}
				_ = json.NewEncoder(writer).Encode(map[string]any{"code": 0, "data": map[string]any{"workspace": workspace, "permissions": []string{"resource.view"}}})
			}))
			defer server.Close()
			identity, err := (Client{}).MemberContext(context.Background(), Target{Endpoint: server.URL, UserToken: "member-token"})
			if err != nil || identity.InstanceUUID != test.want || identity.WorkspaceUUID != "workspace-a" || len(identity.Permissions) != 1 || calls != 1 {
				t.Fatalf("identity=%+v err=%v calls=%d", identity, err, calls)
			}
		})
	}
}

func TestMemberCapabilitiesRecognizesCatalogNames(t *testing.T) {
	aliases := map[string]string{
		"knowledge.base.create":     "knowledge_base.create",
		"knowledge.base.delete":     "knowledge_base.delete",
		"knowledge.base.get":        "knowledge_base.get",
		"knowledge.base.list":       "knowledge_base.list",
		"knowledge.base.retrieve":   "knowledge_base.retrieve",
		"knowledge.base.update":     "knowledge_base.update",
		"knowledge.file.delete":     "knowledge_base.file.delete",
		"knowledge.file.list":       "knowledge_base.file.list",
		"knowledge.file.store":      "knowledge_base.file.store",
		"mcp.server.get":            "mcp_server.get",
		"mcp.server.test":           "mcp_server.test",
		"monitoring.message.detail": "monitoring.message_details",
	}
	for canonical, native := range aliases {
		for _, published := range []string{canonical, native} {
			t.Run(published, func(t *testing.T) {
				calls := 0
				client := Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
					calls++
					if request.URL.Path != "/api/v1/operations" || request.Header.Get("Authorization") != "Bearer member-token" || request.Header.Get("X-API-Key") != "" {
						t.Fatal("invalid member catalog request")
					}
					w := httptest.NewRecorder()
					fmt.Fprintf(w, `{"operations":[{"id":"%s"},{"id":"file.document.upload"}]}`, published)
					return w.Result(), nil
				})}
				caps, err := client.MemberCapabilities(context.Background(), Target{Endpoint: "https://core.invalid", UserToken: "member-token"})
				if err != nil || calls != 1 || !caps.Operations[published] || !caps.Operations["file.document.upload"] {
					t.Fatalf("catalog=%+v calls=%d err=%v", caps, calls, err)
				}
				for _, alias := range aliases {
					if caps.Operations[alias] != (alias == native) {
						t.Errorf("published %s: unexpected capability %s=%t", published, alias, caps.Operations[alias])
					}
				}
				if caps.Operations["mcp_server.update"] || caps.Operations["task.get"] {
					t.Fatal("catalog inferred unadvertised operations")
				}
			})
		}
	}
}

func TestMemberRejectionRetainsStatusForResumingWrites(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-ID", "upload-denied")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"code":"permission_denied","data":null}`)
	}))
	defer server.Close()
	client := Client{}
	target := Target{Endpoint: server.URL, UserToken: "member"}
	_, nativeErr := client.UploadDocument(context.Background(), target, "note.md", []byte("example"))
	_, opErr := client.OperationCall(context.Background(), target, "plugin.permissions.update", nil)
	for _, err := range []error{nativeErr, opErr} {
		failure := result.AsError(err)
		if failure == nil || failure.Type != "requires_member_session" || failure.HTTPStatus != 403 || failure.RequestID != "upload-denied" {
			t.Fatalf("authorization response: %+v", failure)
		}
	}
}
