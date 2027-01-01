package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

var errACPMethodNotFound = errors.New("ACP method not found")

// ACP v1 has one active prompt per session. The daemon buffers steering
// messages. Drain them at turn boundaries, never replay the original turn.
type acp struct {
	cfg     Config
	stdin   io.Writer
	frames  <-chan frame
	next    int
	session string
}

func (a *acp) run(ctx context.Context, checkpoint string, servers []map[string]any, probe *Options) error {
	initCtx, done := context.WithTimeout(ctx, 30*time.Second)
	defer done()
	init, err := a.request(initCtx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientInfo":         map[string]any{"name": "lbctl", "version": "1"},
		"clientCapabilities": map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false},
	})
	if err != nil {
		return err
	}
	if init["protocolVersion"] != float64(1) {
		return errors.New("incompatible ACP version")
	}
	caps, _ := init["agentCapabilities"].(map[string]any)
	sessionCaps, _ := caps["sessionCapabilities"].(map[string]any)
	method := "session/new"
	params := map[string]any{"cwd": a.cfg.Dir, "mcpServers": servers}
	if probe != nil {
		// Newer clients can read the default catalog without creating a thread.
		// A model-specific level list still needs a disposable session.
		if _, ok := sessionCaps["options"].(map[string]any); ok && a.cfg.Selection.Model == "" {
			info, err := a.request(ctx, "session/options", map[string]any{"cwd": a.cfg.Dir})
			if err == nil {
				return a.configure(ctx, info, probe)
			}
			if !errors.Is(err, errACPMethodNotFound) {
				return err
			}
		}
		meta, _ := sessionCaps["_meta"].(map[string]any)
		if _, ok := meta["ephemeral"].(map[string]any); ok && a.cfg.Spec.ID == "codex" {
			params["_meta"] = map[string]any{"codex": map[string]any{"ephemeral": true}}
		}
	}
	stored, err := loadSession(checkpoint)
	if err != nil {
		return err
	}
	if stored != "" {
		if sessionCaps["resume"] != nil && sessionCaps["resume"] != false {
			method = "session/resume"
		} else if caps["loadSession"] == true {
			method = "session/load"
		}
		if method != "session/new" {
			params["sessionId"] = stored
			a.session = stored
		}
	}
	created, err := a.request(ctx, method, params)
	if err != nil {
		return err
	}
	if id, ok := created["sessionId"].(string); ok {
		a.session = id
	}
	if strings.TrimSpace(a.session) == "" || len(a.session) > 1024 {
		return errors.New("invalid ACP session ID")
	}
	if probe != nil || a.cfg.Selection != (Selection{}) {
		if err := a.configure(ctx, created, probe); err != nil || probe != nil {
			return err
		}
	}
	if a.session != stored {
		if err := saveSession(checkpoint, a.session); err != nil {
			return errors.New("cannot save ACP session checkpoint")
		}
	}
	prompt := a.cfg.Prompt
	var deliveryID string
	for turn := 0; turn <= 256; turn++ {
		result, err := a.request(ctx, "session/prompt", map[string]any{
			"sessionId": a.session, "prompt": []map[string]any{{"type": "text", "text": prompt}},
		})
		if err != nil {
			return err
		}
		switch result["stopReason"] {
		case "end_turn":
		case "cancelled":
			return context.Canceled
		default:
			return errors.New("ACP prompt stopped without completing")
		}
		if deliveryID != "" {
			if err := a.cfg.Emit("run.steer.ack", map[string]any{"delivery_id": deliveryID}); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case next, open := <-a.cfg.Steer:
			if !open {
				return nil
			}
			if next.Text == "" {
				return errors.New("empty steering input")
			}
			prompt, deliveryID = next.Text, next.DeliveryID
		default:
			return nil
		}
	}
	return errors.New("too many steering turns")
}

func (a *acp) send(ctx context.Context, body map[string]any) error {
	data, err := json.Marshal(body)
	if err != nil || len(data) > maxFrame {
		return errors.New("invalid ACP request frame")
	}
	return write(ctx, a.stdin, append(data, '\n'))
}

func (a *acp) request(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	a.next++
	if err := a.send(ctx, map[string]any{"jsonrpc": "2.0", "id": a.next, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case f := <-a.frames:
			if f.err != nil {
				return nil, fmt.Errorf("ACP %s interrupted: %w", method, f.err)
			}
			var msg map[string]any
			if err := json.Unmarshal(f.data, &msg); err != nil || msg["jsonrpc"] != "2.0" {
				return nil, errors.New("invalid ACP frame")
			}
			if name, ok := msg["method"].(string); ok {
				if err := a.incoming(ctx, name, msg, method == "session/prompt"); err != nil {
					return nil, err
				}
				continue
			}
			if msg["id"] != float64(a.next) {
				return nil, errors.New("unexpected ACP response ID")
			}
			if msg["error"] != nil {
				if e, ok := msg["error"].(map[string]any); method == "session/options" && ok && e["code"] == float64(-32601) {
					return nil, errACPMethodNotFound
				}
				return nil, fmt.Errorf("ACP %s failed", method)
			}
			result, ok := msg["result"].(map[string]any)
			if !ok {
				return nil, errors.New("missing ACP result")
			}
			return result, nil
		}
	}
}

func (a *acp) incoming(ctx context.Context, method string, msg map[string]any, active bool) error {
	params, _ := msg["params"].(map[string]any)
	id := msg["id"]
	current := active && params["sessionId"] == a.session
	if id == nil {
		if method != "session/update" || !current {
			return nil
		}
		u, _ := params["update"].(map[string]any)
		switch u["sessionUpdate"] {
		case "agent_message_chunk":
			content, _ := u["content"].(map[string]any)
			if content["type"] == "text" {
				text, _ := content["text"].(string)
				return a.cfg.emitText(text)
			}
		case "tool_call", "tool_call_update":
			kind := "tool_call.started"
			if u["sessionUpdate"] == "tool_call_update" {
				kind = "tool_call.updated"
			}
			callID, _ := u["toolCallId"].(string)
			title, _ := u["title"].(string)
			status, _ := u["status"].(string)
			return a.cfg.Emit(kind, map[string]any{"tool_call_id": a.cfg.redact(callID), "title": a.cfg.redact(title), "status": a.cfg.redact(status)})
		}
		return nil
	}
	switch id.(type) {
	case string, float64:
	default:
		return errors.New("invalid ACP request ID")
	}
	reply := map[string]any{"jsonrpc": "2.0", "id": id}
	if method != "session/request_permission" {
		reply["error"] = map[string]any{"code": -32601, "message": "Method not available"}
		return a.send(ctx, reply)
	}
	outcome := map[string]any{"outcome": "cancelled"}
	if current && a.cfg.Permission != nil {
		options := map[string]bool{}
		allowed := map[string]bool{}
		list, _ := params["options"].([]any)
		for _, entry := range list {
			item, _ := entry.(map[string]any)
			key, _ := item["optionId"].(string)
			if key == "" || options[key] {
				return errors.New("invalid ACP permission options")
			}
			options[key] = true
			kind, _ := item["kind"].(string)
			allowed[key] = kind == "allow_once" || kind == "allow_always"
		}
		if len(options) > 0 {
			choice, err := a.cfg.Permission(ctx, params)
			// A missing interaction, timeout or refusal denies only this request.
			// A cancelled run still owns the enclosing session/cancel flow.
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err == nil && choice != "" {
				if !options[choice] {
					return errors.New("unknown ACP permission decision")
				}
				if allowed[choice] {
					outcome = map[string]any{"outcome": "selected", "optionId": choice}
				}
			}
		}
	}
	reply["result"] = map[string]any{"outcome": outcome}
	return a.send(ctx, reply)
}
