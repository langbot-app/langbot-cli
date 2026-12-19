package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/langbot-app/langbot-cli/internal/result"
)

func TestMemberWorkspaceRequestBoundaries(t *testing.T) {
	target := Target{Endpoint: "https://core.example/base", UserToken: "member", WorkspaceUUID: "selected"}
	for _, tc := range []struct {
		name, response, bearer, workspace, key string
		call                                   func(Client, Target) error
	}{
		{"member current", `{"code":0,"data":{"workspace":{"uuid":"selected"},"permissions":[]}}`, "Bearer member", "selected", "", func(c Client, tg Target) error { _, err := c.MemberContext(t.Context(), tg); return err }},
		{"account directory", `{"code":0,"data":{"workspaces":[]}}`, "Bearer member", "", "", func(c Client, tg Target) error { _, err := c.MemberWorkspaces(t.Context(), tg); return err }},
		{"native list", `{"code":0,"data":{"bots":[]}}`, "Bearer member", "selected", "", func(c Client, tg Target) error { _, err := c.Bots(t.Context(), tg); return err }},
		{"operation write", `{"code":0,"data":{}}`, "Bearer member", "selected", "", func(c Client, tg Target) error {
			_, err := c.OperationCall(t.Context(), tg, "bot.update", map[string]any{})
			return err
		}},
		{"operation stream", "event: done\ndata: {}\n\n", "Bearer member", "selected", "", func(c Client, tg Target) error {
			return c.OperationStream(t.Context(), tg, "assistant.stream", nil, func(any) error { return nil })
		}},
		{"public info", `{"code":0,"data":{"version":"v1","edition":"community"}}`, "Bearer member", "", "", func(c Client, tg Target) error {
			_, err := c.Raw(t.Context(), tg, http.MethodGet, infoPath)
			return err
		}},
		{"account login", `{"code":0,"data":{"token":"new"}}`, "", "", "", func(c Client, tg Target) error {
			_, err := c.Login(t.Context(), tg, "u@example.invalid", "synthetic", nil)
			return err
		}},
		{"API key", `{"code":0,"data":{"bots":[]}}`, "", "", "key", func(c Client, tg Target) error {
			tg.UserToken = ""
			tg.APIKey = "key"
			_, err := c.Bots(t.Context(), tg)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count := 0
			c := Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				count++
				if r.URL.Host != "core.example" || r.Header.Get("Authorization") != tc.bearer || r.Header.Get("X-Workspace-Id") != tc.workspace || r.Header.Get("X-API-Key") != tc.key {
					t.Fatalf("incorrect credential scope: %s", r.URL.Path)
				}
				header := http.Header{"Content-Type": []string{"application/json"}}
				if tc.name == "operation stream" {
					header.Set("Content-Type", "text/event-stream")
				}
				return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})}
			if err := tc.call(c, target); err != nil || count != 1 {
				t.Fatalf("requests=%d err=%v", count, err)
			}
		})
	}
	for _, application := range []bool{false, true} {
		count := 0
		c := Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			count++
			if r.URL.Host != "core.example" {
				t.Fatal("request followed external redirect")
			}
			return &http.Response{StatusCode: http.StatusTemporaryRedirect, Header: http.Header{"Location": []string{"https://other.example/leak"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		})}
		var err error
		if application {
			_, err = c.OperationCall(t.Context(), target, "bot.update", nil)
		} else {
			_, err = c.Bots(t.Context(), target)
		}
		if err == nil || count != 1 {
			t.Fatalf("redirected request count=%d, error=%v", count, err)
		}
	}
}

func TestOperationStreamFramingAndFailures(t *testing.T) {
	for _, test := range []struct {
		name, body, failure string
		status              int
		values              []any
	}{
		{"events", ": heartbeat\r\n\r\ndata: {\"value\":\r\ndata: 42}\r\n\r\nevent: done\r\ndata: {}\r\n\r\n", "", 200, []any{map[string]any{"value": json.Number("42")}}},
		{"error", "event: error\ndata: {\"code\":\"permission_denied\",\"msg\":\"denied\"}\n\n", "server", 200, nil},
		{"disconnect", "data: 1\n\n", "network", 200, []any{json.Number("1")}},
		{"bad json", "data: not-json\n\n", "incompatible", 200, nil},
		{"denied", `{"code":"permission_denied","data":null}`, "permission", 403, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Method != "POST" || request.URL.Path != "/api/v1/operations/agent.debug.stream/stream" {
					t.Error(request.URL)
				}
				writer.Header().Set("Content-Type", "text/event-stream")
				writer.WriteHeader(test.status)
				fmt.Fprint(writer, test.body)
			}))
			defer server.Close()
			var values []any
			err := (Client{}).OperationStream(context.Background(), Target{Endpoint: server.URL}, "agent.debug.stream", nil, func(value any) error { values = append(values, value); return nil })
			if test.failure == "" && err != nil || test.failure != "" && (err == nil || result.AsError(err).Type != test.failure) {
				t.Fatalf("error=%v want %s", err, test.failure)
			}
			if !reflect.DeepEqual(values, test.values) {
				t.Fatalf("values=%#v", values)
			}
		})
	}
}

func TestOperationCallPreservesJSONTypes(t *testing.T) {
	for _, payload := range []string{`null`, `[1,"two"]`, `42`, `"hello"`, `{"count":9007199254740993}`} {
		t.Run(payload, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				fmt.Fprintf(writer, `{"code":0,"data":%s}`, payload)
			}))
			defer server.Close()
			value, err := (Client{}).OperationCall(context.Background(), Target{Endpoint: server.URL}, "stats.basic", nil)
			encoded, _ := json.Marshal(value)
			if err != nil || string(encoded) != payload {
				t.Fatalf("value=%s err=%v", encoded, err)
			}
		})
	}
}

func TestOperationRejectsRedirectsAndInvalidIDs(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		http.Redirect(writer, request, "/another", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	client := Client{}
	if _, err := client.OperationCall(context.Background(), Target{Endpoint: server.URL}, "../secrets", nil); err == nil || requests != 0 {
		t.Fatal("invalid operation reached transport")
	}
	if _, err := client.OperationCall(context.Background(), Target{Endpoint: server.URL}, "agent.list", nil); err == nil || requests != 1 {
		t.Fatal("redirect followed")
	}
}
