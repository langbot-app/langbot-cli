package command

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/langbot-app/langbot-cli/internal/api"
	"github.com/langbot-app/langbot-cli/internal/result"
)

func TestAssistantChatConversation(t *testing.T) {
	revision, status := 0, "ready"
	var calls []string
	var turns []map[string]any
	view := func() map[string]any {
		out := map[string]any{"uuid": "room", "revision": revision, "status": status, "messages": []any{}, "pending": []any{}}
		if status == "approval" {
			out["pending"] = []any{map[string]any{"name": "workspace_call", "arguments": map[string]any{"operation_id": "skill.update", "round": revision}}}
		}
		return out
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if operationPreflight(w, r, true) {
			return
		}
		op := strings.TrimPrefix(r.URL.Path, "/api/v1/operations/")
		calls = append(calls, op)
		if r.Header.Get("X-API-Key") != "" || r.Header.Get("Authorization") == "" {
			t.Error("expected member credentials")
		}
		if op == "assistant.stream/stream" {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			turns = append(turns, body)
			if body["conversation_id"] != "room" || body["revision"] != float64(revision) {
				t.Errorf("turn %+v", body)
			}
			revision++
			status = "approval"
			if body["approved"] == false {
				status = "ready"
			}
			w.Header().Set("Content-Type", "text/event-stream")
			data, _ := json.Marshal(view())
			fmt.Fprintf(w, "data: {\"kind\":\"completed\",\"data\":%s}\n\nevent: done\ndata: {}\n\n", data)
			return
		}
		if op != "assistant.create" && op != "assistant.get" {
			t.Errorf("unexpected op %s", op)
		}
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": view()})
	}))
	defer server.Close()
	for _, tc := range []struct {
		args   []string
		want   int
		status string
	}{
		{[]string{"--message", "hello", "--yes"}, 0, "approval"},
		{[]string{"room", "--yes"}, 0, "approval"},
		{[]string{"room", "--approve", "--yes"}, 2, ""},
		{[]string{"room", "--approve", "--revision", "0", "--yes"}, 6, "approval"},
		{[]string{"room", "--approve", "--revision", "1", "--yes"}, 0, "approval"},
		{[]string{"room", "--reject", "--revision", "2", "--yes"}, 0, "ready"},
	} {
		code, output := operationCLI(t, server, "", append([]string{"assistant", "chat"}, tc.args...)...)
		if code != tc.want || (tc.status != "" && !strings.Contains(output, tc.status)) {
			t.Fatalf("%v = %d %s", tc.args, code, output)
		}
	}
	if !reflect.DeepEqual(calls, []string{"assistant.create", "assistant.stream/stream", "assistant.get", "assistant.get", "assistant.get", "assistant.stream/stream", "assistant.get", "assistant.stream/stream"}) || len(turns) != 3 || turns[0]["text"] != "hello" || turns[1]["approved"] != true || turns[2]["approved"] != false {
		t.Fatalf("calls %v, turns %v", calls, turns)
	}
}

func TestAssistantChatUncertainStreamOnlyReadsProgress(t *testing.T) {
	for _, tc := range []struct {
		name, frame string
		code        int
	}{
		{"disconnected", "", 7}, {"stale", "data: {\"kind\":\"error\",\"code\":\"stale_turn\"}\n\n", 6},
		{"missing result", "event: done\ndata: {}\n\n", 7},
		{"wrong conversation", "data: {\"kind\":\"completed\",\"data\":{\"uuid\":\"another\",\"revision\":3,\"status\":\"ready\"}}\n\n", 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if operationPreflight(w, r, true) {
					return
				}
				op := strings.TrimPrefix(r.URL.Path, "/api/v1/operations/")
				calls = append(calls, op)
				switch op {
				case "assistant.get":
					status := "ready"
					if len(calls) > 1 {
						status = "running"
					}
					fmt.Fprintf(w, `{"code":0,"data":{"uuid":"room","revision":2,"status":%q}}`, status)
				case "assistant.stream/stream":
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, tc.frame)
				default:
					t.Errorf("unexpected %s", op)
				}
			}))
			defer server.Close()
			code, output := operationCLI(t, server, "", "assistant", "chat", "room", "--message", "once", "--yes")
			if code != tc.code || !strings.Contains(output, "running") || !reflect.DeepEqual(calls, []string{"assistant.get", "assistant.stream/stream", "assistant.get"}) {
				t.Fatalf("%v %d %s", calls, code, output)
			}
		})
	}
}

func TestAssistantChatPromptShowsBatchForEachDecision(t *testing.T) {
	reader := bufio.NewReader(strings.NewReader("yes\nno\n\n"))
	for _, want := range []any{true, false, nil} {
		var out bytes.Buffer
		body, err := chatPrompt(context.Background(), reader, &out, chatView{revision: 8, status: "approval", data: map[string]any{"pending": []any{map[string]any{"name": "change", "arguments": map[string]any{"risk": "write"}}}}})
		if err != nil || body["approved"] != want || !strings.Contains(out.String(), "change") || !strings.Contains(out.String(), "write") || !strings.Contains(out.String(), "8") {
			t.Fatalf("%v %v %s", body, err, &out)
		}
	}
}

func TestAssistantChatInterruptAtIdlePrompt(t *testing.T) {
	for _, status := range []string{"ready", "approval"} {
		t.Run(status, func(t *testing.T) {
			input, sender := io.Pipe()
			defer input.Close()
			defer sender.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := chatPrompt(ctx, bufio.NewReader(input), io.Discard, chatView{status: status})
				done <- err
			}()
			cancel()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("cancelled prompt returned success")
				}
			case <-time.After(time.Second):
				t.Fatal("cancelled prompt is waiting for another line")
			}
		})
	}
}

func TestAssistantSetupChoicesUseReviewedRevision(t *testing.T) {
	selected := []string{"--choose", "bot=new", "--choose", "model=slot=vendor=a", "--revision", "1", "--yes"}
	plan := map[string]any{"summary": "Select a model", "fields": []any{
		map[string]any{"key": "bot", "label": "Bot", "selected": "reuse", "options": []any{map[string]any{"id": "reuse"}, map[string]any{"id": "new"}}},
		map[string]any{"key": "model=slot", "label": "Model", "selected": "first", "options": []any{map[string]any{"id": "first"}, map[string]any{"id": "vendor=a"}}},
	}}
	for _, tc := range []struct {
		name                string
		args                []string
		response            string
		want, reads, writes int
	}{
		{"read", nil, "", 0, 1, 0},
		{"choice", selected, "approval", 0, 1, 1},
		{"disconnected", selected, "disconnect", 7, 2, 1},
		{"absent endpoint", selected, "404", 5, 2, 1},
		{"revoked", selected, "403", 4, 2, 1},
		{"expired session", selected, "401", 3, 2, 1},
		{"unclassified forbidden", selected, "403 without code", 3, 2, 1},
		{"concurrent turn", selected, "409", 6, 2, 1},
		{"missing field", []string{"--choose", "bot=new", "--revision", "1", "--yes"}, "", 2, 1, 0},
		{"unknown option", []string{"--choose", "bot=new", "--choose", "model=slot=missing", "--revision", "1", "--yes"}, "", 2, 1, 0},
		{"repeated field", []string{"--choose", "bot=new", "--choose", "bot=reuse", "--revision", "1", "--yes"}, "", 2, 1, 0},
		{"stale", []string{"--choose", "bot=new", "--revision", "0", "--yes"}, "", 6, 1, 0},
		{"missing revision", []string{"--choose", "bot=new", "--yes"}, "", 2, 0, 0},
		{"mixed with approval", []string{"--choose", "bot=new", "--approve", "--revision", "1", "--yes"}, "", 2, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads, writes := 0, 0
			transport := operationTransport(func(r *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				if operationPreflight(w, r, true) {
					return w.Result(), nil
				}
				if r.Header.Get("Authorization") == "" || r.Header.Get("X-API-Key") != "" {
					t.Fatal("expected a member request")
				}
				data := map[string]any{"uuid": "room", "status": "choice", "revision": 1, "choice_plan": plan}
				switch r.URL.Path {
				case "/api/v1/operations/assistant.get":
					reads++
				case "/api/v1/assistant/conversations/room/turn":
					writes++
					var body map[string]any
					if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil || !reflect.DeepEqual(body, map[string]any{"revision": float64(1), "choices": map[string]any{"bot": "new", "model=slot": "vendor=a"}}) {
						t.Fatalf("unreviewed payload %v", body)
					}
					switch tc.response {
					case "disconnect":
						return nil, io.ErrUnexpectedEOF
					case "404":
						http.NotFound(w, r)
						return w.Result(), nil
					case "401":
						w.WriteHeader(http.StatusUnauthorized)
						fmt.Fprint(w, `{"code":"permission_denied"}`)
						return w.Result(), nil
					case "403 without code":
						w.WriteHeader(http.StatusForbidden)
						return w.Result(), nil
					case "403":
						w.WriteHeader(http.StatusForbidden)
						fmt.Fprint(w, `{"code":"permission_denied"}`)
						return w.Result(), nil
					case "409":
						w.WriteHeader(http.StatusConflict)
						fmt.Fprint(w, `{"code":"stale_turn"}`)
						return w.Result(), nil
					}
					data = map[string]any{"uuid": "room", "revision": 2, "status": "approval", "pending": []any{map[string]any{"name": "workspace_call", "arguments": map[string]any{}}}}
				default:
					t.Fatalf("unexpected request %s", r.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
				return w.Result(), nil
			})
			args := append([]string{"--as-member", "assistant", "chat", "room"}, tc.args...)
			rc, out := operationCLITransport(t, &httptest.Server{URL: "https://assistant.invalid"}, "", transport, args...)
			if rc != tc.want || reads != tc.reads || writes != tc.writes {
				t.Fatalf("exit=%d reads=%d writes=%d: %s", rc, reads, writes, out)
			}
			var compact bytes.Buffer
			if err := json.Compact(&compact, []byte(out)); err != nil {
				t.Fatal(err)
			}
			if tc.name == "read" && (!strings.Contains(compact.String(), `"requires_input":true`) || !strings.Contains(compact.String(), `"model=slot="`)) {
				t.Fatalf("missing setup command template: %s", out)
			}
			if tc.response == "approval" && !strings.Contains(compact.String(), `"status":"approval"`) {
				t.Fatalf("missing separate approval: %s", out)
			}
		})
	}
}

func TestAssistantSetupChoicesRejectInvalidConversationPath(t *testing.T) {
	client := api.Client{Transport: operationTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network request"); return nil, nil })}
	for _, id := range []string{"", "..", "a/b", `a\b`, "a?b"} {
		_, err := client.AssistantSetupChoices(context.Background(), api.Target{UserToken: "member"}, id, 1, map[string]string{"bot": "new"})
		if result.AsError(err).Kind != "input" {
			t.Fatalf("invalid conversation %q: %v", id, err)
		}
	}
}
