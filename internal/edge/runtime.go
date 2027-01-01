package edge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/langbot-app/langbot-cli/internal/harness"
	"github.com/langbot-app/langbot-cli/internal/result"
	"golang.org/x/net/websocket"
)

type Runtime struct {
	URL, ID, Workspace, Key string
	Policy                  Policy
	Once                    bool
	// A non-nil inventory denotes a paired or native runtime, including detection-only mode.
	Detected, MissingAdapters []string
	Version                   string
	OnReady                   func()
	// A profile may request a new inventory handshake. Only the connection
	// loop owns the set of active and queued runs.
	ReloadWhenIdle <-chan struct{}
	AllowStart     func(string) bool
}

type frame struct {
	Type        string            `json:"type"`
	RequestID   string            `json:"request_id"`
	Provider    string            `json:"provider"`
	Model       string            `json:"model"`
	Selection   harness.Selection `json:"runtime_options"`
	Version     int               `json:"version"`
	RunID       string            `json:"run_id"`
	Token       string            `json:"run_token"`
	Expires     int64             `json:"expires_at"`
	Harness     harness.Spec      `json:"harness"`
	Prompt      string            `json:"prompt"`
	DeliveryID  string            `json:"delivery_id"`
	Text        string            `json:"text"`
	Session     string            `json:"session_id"`
	Workspace   string            `json:"workspace_id"`
	Agent       string            `json:"agent_id"`
	InputMode   string            `json:"input_mode"`
	Attachments []struct {
		Ref      string `json:"ref"`
		Name     string `json:"name"`
		Size     *int64 `json:"size"`
		MIMEType string `json:"mime_type"`
	} `json:"attachments"`
	MCP       []map[string]any `json:"mcp_servers"`
	Resources json.RawMessage  `json:"resources"`
}

type activeRun struct {
	cancel  context.CancelFunc
	steer   chan harness.Steer
	session string
	ready   chan struct{}
}

// Only the connection loop mutates the queues. A cancelled waiter can leave
// immediately without releasing the session still owned by an earlier turn.
type sessionQueues map[string][]chan struct{}

func (q sessionQueues) enqueue(session string) chan struct{} {
	ready := make(chan struct{})
	q[session] = append(q[session], ready)
	if len(q[session]) == 1 {
		close(ready)
	}
	return ready
}

func (q sessionQueues) finish(run activeRun) {
	queue := q[run.session]
	i := slices.Index(queue, run.ready)
	queue = slices.Delete(queue, i, i+1)
	if len(queue) == 0 {
		delete(q, run.session)
		return
	}
	q[run.session] = queue
	if i == 0 {
		close(queue[0])
	}
}

func (r Runtime) Serve(ctx context.Context) error {
	var err error
	r.URL, err = serviceURL(r.URL)
	if err != nil {
		return err
	}
	if len(r.ID) > 63 || !idPattern.MatchString(r.ID) || r.Workspace != "" && !idPattern.MatchString(r.Workspace) || r.Key == "" || strings.ContainsAny(r.Key, " \r\n\t") {
		return result.New("input", "Expected runtime ID and Workspace API key on stdin")
	}
	ids := r.Policy.ids()
	if len(ids) == 0 && r.Detected == nil {
		return result.New("permission", "Review an approved harness with lbctl runtime trust before starting")
	}
	for _, id := range ids {
		if len(ids) > 64 || len(id) > 63 || !idPattern.MatchString(id) {
			return result.New("input", "Invalid harness ID")
		}
	}
	if r.Detected != nil {
		if r.ID != "local" && (!deviceKey.MatchString(r.Key) || r.Workspace == "") {
			return result.New("auth", "Missing paired runtime credentials")
		}
		for _, id := range r.Detected {
			if !slices.ContainsFunc(harness.Builtins(), func(spec harness.Spec) bool { return spec.ID == id }) {
				return result.New("input", "Expected a built-in runtime program")
			}
		}
		if ids == nil {
			ids = []string{}
		}
	}
	rejections := 0
	delay := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err = r.connect(ctx, ids)
		if ctx.Err() != nil {
			return nil
		}
		if err == nil || r.Once || result.AsError(err).Kind != "network" {
			return err
		}
		if time.Since(start) > time.Minute {
			delay = time.Second
		}
		// Retry network outages. A repeated HTTP rejection can mean that
		// the device was revoked while disconnected (no WebSocket frame).
		if result.AsError(err).Reason == "upgrade_rejected" {
			rejections++
			if rejections >= 4 {
				return result.New("network", "Core repeatedly rejected the paired connection. Check availability and device access before reconnecting")
			}
		} else {
			rejections = 0
		}
		select {
		case <-ctx.Done():
			return nil
		case <-r.ReloadWhenIdle:
			return nil
		case <-time.After(delay):
			delay = min(30*time.Second, 2*delay)
		}
	}
	return nil
}

func (r Runtime) connect(parent context.Context, ids []string) error {
	u, _ := url.Parse(r.URL)
	origin := u.Scheme + "://" + u.Host
	config, err := websocket.NewConfig("ws"+strings.TrimPrefix(r.URL, "http")+gateway+"/ws", origin)
	if err != nil {
		return result.New("input", "Invalid runtime endpoint")
	}
	config.Header.Set("Authorization", "Bearer "+r.Key)
	if r.Workspace != "" {
		config.Header.Set("X-Workspace-Id", r.Workspace)
	}
	dialCtx, stop := context.WithTimeout(parent, 15*time.Second)
	ws, err := config.DialContext(dialCtx)
	stop()
	if err != nil {
		failure := result.New("network", "Runtime handshake failed. Check Core availability and Workspace access")
		if dial, ok := err.(*websocket.DialError); ok && dial.Err == websocket.ErrBadStatus && r.Detected != nil && r.ID != "local" {
			failure.Reason = "upgrade_rejected"
		}
		return failure
	}
	ws.MaxPayloadBytes = 512 << 10
	ctx, cancel := context.WithCancel(parent)
	// Interrupt the reader immediately, but let Close write its WebSocket
	// frame and TLS close notification within a bounded grace period.
	interrupt := context.AfterFunc(ctx, func() { _ = ws.SetReadDeadline(time.Now()) })
	var wg sync.WaitGroup
	defer func() {
		cancel()
		_ = ws.SetWriteDeadline(time.Now().Add(time.Second))
		_ = ws.Close()
		wg.Wait()
		interrupt()
	}()
	var lock sync.Mutex
	send := func(value any) error {
		lock.Lock()
		defer lock.Unlock()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		encoded, err := json.Marshal(value)
		if err != nil || len(encoded) > 512<<10 {
			return result.New("input", "Runtime control message exceeds 512 KiB")
		}
		if err := websocket.Message.Send(ws, string(encoded)); err != nil {
			cancel()
			return err
		}
		return nil
	}
	disconnected := result.New("network", "Runtime disconnected. Active runs were cancelled")
	hello := map[string]any{
		"type": "runtime.hello", "version": 1, "runtime_id": r.ID, "harnesses": ids,
		"runtime_options": true, "runtime_probe": true,
		"capabilities": []string{"input_on_demand"},
	}
	if r.Detected != nil {
		hello["detected"] = r.Detected
		hello["missing_adapters"] = r.MissingAdapters
		hello["lbctl_version"] = r.Version
	}
	if err = send(hello); err != nil {
		return disconnected
	}
	_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	var ready frame
	err = websocket.JSON.Receive(ws, &ready)
	if ready.Type == "runtime.revoked" {
		return revoked()
	}
	if err != nil || ready.Type != "runtime.ready" || ready.Version != 1 {
		return result.New("incompatible", "Core did not accept runtime protocol v1 or the supplied credentials")
	}
	if r.OnReady != nil {
		r.OnReady()
	}
	frames := make(chan frame)
	wg.Go(func() {
		defer close(frames)
		for {
			var f frame
			_ = ws.SetReadDeadline(time.Now().Add(65 * time.Second))
			if websocket.JSON.Receive(ws, &f) != nil {
				return
			}
			select {
			case frames <- f:
			case <-ctx.Done():
				return
			}
		}
	})
	probes := make(chan struct{}, 2)
	runs := make(map[string]activeRun)
	queues := make(sessionQueues)
	type completion struct {
		id  string
		err error
	}
	finished := make(chan completion)
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	fail := func(id, message string) {
		_ = send(map[string]string{"type": "run.failed", "run_id": id, "error": message})
	}
	for {
		var reload <-chan struct{}
		if len(runs) == 0 {
			reload = r.ReloadWhenIdle
		}
		select {
		case <-reload:
			return nil
		case <-ctx.Done():
			return disconnected
		case <-ticker.C:
			if send(map[string]string{"type": "runtime.ping"}) != nil {
				return disconnected
			}
		case done := <-finished:
			run := runs[done.id]
			run.cancel()
			delete(runs, done.id)
			if done.err == context.Canceled {
				_ = send(map[string]any{"type": "run.cancelled", "run_id": done.id, "cleanup_confirmed": true})
			} else if done.err != nil {
				reason := "Local execution failed"
				switch {
				case done.err == context.DeadlineExceeded:
					reason = "Run deadline expired"
				case result.AsError(done.err).Kind == "permission":
					reason = "Local harness or run authorization denied"
				}
				fail(done.id, reason)
			} else if send(map[string]string{"type": "run.completed", "run_id": done.id}) != nil {
				return disconnected
			}
			queues.finish(run)
			if r.Once {
				return done.err
			}
		case f, ok := <-frames:
			if !ok {
				return disconnected
			}
			switch f.Type {
			case "runtime.revoked":
				return revoked()
			case "runtime.ping":
				// A second connection with our identity triggered a Core
				// liveness check. Only echo a bounded challenge ID.
				if probeID.MatchString(f.RequestID) && send(map[string]string{"type": "runtime.pong", "request_id": f.RequestID}) != nil {
					return disconnected
				}
			case "runtime.pong":
				continue
			case "runtime.options":
				// Keep startup I/O out of the control loop. Disconnect cancels pending
				// probes together with their children, without blocking unrelated runs.
				if !probeID.MatchString(f.RequestID) {
					continue
				}
				select {
				case probes <- struct{}{}:
					wg.Go(func() {
						defer func() { <-probes }()
						_ = send(r.options(ctx, f))
					})
				default:
					_ = send(unavailable(f.RequestID))
				}
			case "run.cancel", "run.steer":
				run, exists := runs[f.RunID]
				if !exists {
					continue
				}
				if f.Type == "run.cancel" {
					run.cancel()
					continue
				}
				select {
				case run.steer <- harness.Steer{Text: f.Text, DeliveryID: f.DeliveryID}:
				default:
					run.cancel()
				}
			case "run.start":
				if !idPattern.MatchString(f.RunID) {
					return result.New("incompatible", "Invalid run ID")
				}
				if _, duplicate := runs[f.RunID]; duplicate {
					continue
				}
				if r.AllowStart != nil && !r.AllowStart(f.Harness.ID) {
					fail(f.RunID, "Local harness unavailable")
					continue
				}
				if f.Session == "" {
					f.Session = f.RunID
				}
				if f.Workspace == "" {
					f.Workspace = r.Workspace
				}
				key, _ := json.Marshal([]string{r.URL, r.ID, f.Workspace, f.Agent, f.Harness.ID, f.Session})
				session := fmt.Sprintf("%x", sha256.Sum256(key))
				if len(runs) >= 8 || r.Once && len(runs) != 0 {
					fail(f.RunID, "Runtime is busy")
					continue
				}
				runCtx, end := context.WithDeadline(ctx, time.Unix(f.Expires, 0))
				steer := make(chan harness.Steer, 8)
				ready := queues.enqueue(session)
				runs[f.RunID] = activeRun{end, steer, session, ready}
				wg.Go(func() {
					var err error
					select {
					case <-runCtx.Done():
						err = runCtx.Err()
					case <-ready:
						err = r.execute(runCtx, f, session, steer, send)
					}
					if runCtx.Err() != nil && (err == nil || result.AsError(err).Kind != "recovery_required") {
						err = runCtx.Err()
					}
					select {
					case finished <- completion{f.RunID, err}:
					case <-ctx.Done():
					}
				})
			default:
				return result.New("incompatible", "Unexpected runtime message")
			}
		}
	}
}

func revoked() error {
	return result.New("auth", "Core revoked this runtime. Remove the local connection and pair again with a new code")
}
