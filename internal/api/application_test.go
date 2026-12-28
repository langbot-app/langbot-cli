package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestSkillPackageExportBoundaries(t *testing.T) {
	archive := bytes.Repeat([]byte{0, 1, 255}, 420_000)
	encoded := base64.StdEncoding.EncodeToString(archive)
	// This credential actually occurs in both the base64 stream and the metadata.
	secret := encoded[:4]
	meta := map[string]any{"content": encoded, "sha256": fmt.Sprintf("%x", sha256.Sum256(archive)), "size": len(archive), "manifest": map[string]any{"source": "redact " + secret}}
	body, err := json.Marshal(map[string]any{"code": 0, "data": meta})
	if err != nil {
		t.Fatal(err)
	}
	read := func(payload []byte, maxArchive, maxMeta int) (*SkillPackageFile, error) {
		res := &http.Response{Body: io.NopCloser(bytes.NewReader(payload)), StatusCode: 200, ContentLength: -1}
		return readSkillPackageExport(t.Context(), res, Target{APIKey: secret}, maxArchive, maxMeta, skillTestOutput(t))
	}
	pkg, err := read(body, len(archive), maxResponseBytes)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if n, err := pkg.WriteTo(&output); err != nil || n != int64(len(archive)) || !bytes.Equal(output.Bytes(), archive) {
		t.Fatalf("archive length %d: %v", n, err)
	}
	if _, exists := pkg.Metadata["content"]; exists || strings.Contains(fmt.Sprint(pkg.Metadata), secret) {
		t.Fatal("export leaked content or left metadata unredacted")
	}
	for _, tc := range []struct {
		payload       string
		archive, meta int
		want          string
	}{
		{string(body), len(archive) - 3, maxResponseBytes, "incompatible"},
		{string(body), len(archive), 8, "incompatible"},
		{`{"data":null,"code":"resource_not_found"}`, 16, 256, "server"},
		{`{"data":{"content":"YQ=="}}`, 16, 256, "incompatible"},
		{`{"data":{"content":"YQ=="},"code":0}{}`, 16, 256, "incompatible"},
		{`{"data":{"content":123},"code":0}`, 16, 256, "input"},
	} {
		_, err := read([]byte(tc.payload), tc.archive, tc.meta)
		if err == nil || result.AsError(err).Kind != tc.want {
			t.Errorf("limit %d/%d: %v", tc.archive, tc.meta, err)
		}
	}
	for _, field := range []string{"sha256", "size"} {
		bad := map[string]any{"code": 0, "data": map[string]any{"content": "YQ==", field: "unexpected"}}
		payload, _ := json.Marshal(bad)
		pkg, err := read(payload, 16, 256)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = pkg.WriteTo(io.Discard); err == nil || result.AsError(err).Kind != "incompatible" {
			t.Errorf("accepted invalid %s: %v", field, err)
		}
	}
}

func skillTestOutput(t *testing.T) func() (*os.File, error) {
	return func() (*os.File, error) {
		f, err := os.CreateTemp(t.TempDir(), "skill")
		if err == nil {
			t.Cleanup(func() { f.Close() })
		}
		return f, err
	}
}

func TestSkillPackageExportReportsServerErrorBeforeOutputError(t *testing.T) {
	// A short/unknown-length response can start like a success and still end
	// with a business error. An unavailable destination must not obscure it.
	for _, tc := range []struct{ wire, kind string }{
		{`{"code":0,"data":{"content":"YQ=="},"code":"resource_not_found"}`, "server"},
		{`{"code":0,"data":{"content":"YQ=="},"data":"denied","code":"permission_denied"}`, "server"},
		{`{"code":0,"data":{"content":"YQ=="}}`, "input"},
	} {
		res := &http.Response{Body: io.NopCloser(strings.NewReader(tc.wire)), StatusCode: 200, ContentLength: -1}
		_, err := readSkillPackageExport(t.Context(), res, Target{}, 16, 256, func() (*os.File, error) {
			return nil, result.New("input", "cannot stage output")
		})
		if err == nil || result.AsError(err).Kind != tc.kind {
			t.Errorf("%s: got %v, want %s", tc.wire, err, tc.kind)
		}
	}
}

func TestSkillPackageExportWireLayouts(t *testing.T) {
	const prefix = `{"code":0,"data":{"content":"`
	input := strings.Repeat("QUJD", (1<<20)/4+20)
	for _, tc := range []struct {
		name, body, want string
		length           int64
		kind             string
	}{
		{"normal content length", prefix + input + `","tag":9007199254740993}}`, "large", 1, ""},
		{"chunked", prefix + input + `","tag":9007199254740993}}`, "large", -1, ""},
		{"fields reordered", `{"data":{"tag":9007199254740993,"content":"YQ=="},"code":0}`, "a", -1, ""},
		{"escaped base64", prefix + `Y\u0051==","tag":9007199254740993}}`, "a", -1, ""},
		{"escaped after full chunks", prefix + input + `\u0059Q==","tag":9007199254740993}}`, "large+a", -1, ""},
		{"duplicate content", prefix + `YQ==","content":"Yg==","tag":9007199254740993}}`, "b", -1, ""},
		{"duplicate escaped key", prefix + `YQ==","cont\u0065nt":"","tag":9007199254740993}}`, "", -1, ""},
		{"wrong final content type", prefix + `YQ==","content":false}}`, "", -1, "input"},
		{"bad tail", prefix + `YQ==","tag":} }`, "", -1, "incompatible"},
		{"trailing JSON", prefix + `YQ=="}} true`, "", -1, "incompatible"},
		{"raw newline", prefix + "YQ==\n" + `"}}`, "", -1, "incompatible"},
		{"declared too short", prefix + input + `"}}`, "", 2, "incompatible"},
		{"declared too long", prefix + input + `"}}`, "", 3, "incompatible"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			length := tc.length
			switch length {
			case 1:
				length = int64(len(tc.body))
			case 2:
				length = int64(len(tc.body) - 1)
			case 3:
				length = int64(len(tc.body) + 1)
			}
			res := &http.Response{Body: io.NopCloser(strings.NewReader(tc.body)), StatusCode: 200, ContentLength: length}
			pkg, err := readSkillPackageExport(t.Context(), res, Target{}, 2<<20, 2<<20, skillTestOutput(t))
			if tc.kind != "" {
				if err == nil || result.AsError(err).Kind != tc.kind {
					t.Fatalf("want %s; got %v", tc.kind, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if pkg.Metadata["tag"] != json.Number("9007199254740993") {
				t.Fatalf("metadata changed: %v", pkg.Metadata)
			}
			want := tc.want
			if strings.HasPrefix(want, "large") {
				want = strings.Repeat("ABC", len(input)/4)
				if tc.want == "large+a" {
					want += "a"
				}
			}
			var saved bytes.Buffer
			if _, err := pkg.WriteTo(&saved); err != nil || saved.String() != want {
				t.Fatalf("invalid export: %v, length %d", err, saved.Len())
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

func TestKnowledgeDocumentWireLimits(t *testing.T) {
	target := Target{Endpoint: "https://core.invalid"}
	calls := 0
	reply := strings.NewReader("")
	client := Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(reply)}, nil
	})}
	oversized := map[string]any{"text": strings.Repeat("a", 1<<20)}
	for _, id := range []string{"bot.update", "knowledge.document.save_extra", "knowledge.base.create"} {
		_, err := client.OperationCall(t.Context(), target, id, oversized)
		if err == nil || result.AsError(err).Kind != "input" {
			t.Fatalf("unbounded request: %s: %v", id, err)
		}
	}
	// Control characters still require JSON escaping and may exceed Core's
	// request budget even when the Markdown alone fits.
	_, err := client.OperationCall(t.Context(), target, "knowledge.document.save", map[string]any{"markdown": strings.Repeat("\x01", 2<<20)})
	if err == nil || result.AsError(err).Kind != "input" || calls != 0 {
		t.Fatalf("oversized body reached Core: calls=%d err=%v", calls, err)
	}
	reply = strings.NewReader(strings.Repeat("x", maxResponseBytes+1))
	_, err = client.OperationCall(t.Context(), target, "bot.get", nil)
	if err == nil || result.AsError(err).Kind != "network" {
		t.Fatalf("ordinary response budget changed: %v", err)
	}
	reply = strings.NewReader(strings.Repeat("x", maxKnowledgeResponseBytes+1))
	_, err = client.OperationCall(t.Context(), target, "knowledge.document.restore", nil)
	if err == nil || result.AsError(err).Type != "result_unknown" || calls != 2 {
		t.Fatalf("lost receipt: calls=%d err=%v", calls, err)
	}
}
