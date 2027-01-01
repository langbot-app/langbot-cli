package harness

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

const maxFrame = 32 << 20

// State is local to one gateway, workspace, conversation, working directory
// and exact harness. Never accept a native session ID from the network.
func (cfg Config) state(executable, dir string) (home, checkpoint string, release func(), err error) {
	if cfg.Policy.SessionDir == "" || cfg.SessionKey == "" {
		tmp, e := os.MkdirTemp("", "lbctl-harness-")
		if e != nil {
			return "", "", nil, errors.New("cannot prepare temporary agent home")
		}
		return tmp, "", func() { _ = os.RemoveAll(tmp) }, nil
	}
	base := cfg.Policy.SessionDir
	if !filepath.IsAbs(base) || os.MkdirAll(base, 0700) != nil {
		return "", "", nil, errors.New("invalid local session directory")
	}
	hash, _ := Digest(cfg.Spec)
	identity := []string{cfg.SessionKey, dir, executable, hash}
	// Preserve old checkpoints for the inherited configuration. A changed
	// selection must never resume a thread from a different provider/model.
	if cfg.Selection != (Selection{}) {
		identity = append(identity, cfg.Selection.Provider, cfg.Selection.Model, cfg.Selection.Effort)
	}
	encoded, _ := json.Marshal(identity)
	key := digest(encoded)
	lock := flock.New(filepath.Join(base, key+".lock"))
	locked, e := lock.TryLock()
	if e != nil || !locked {
		return "", "", nil, errors.New("harness session unavailable or busy")
	}
	return filepath.Join(base, key+".home"), filepath.Join(base, key+".json"), func() { _ = lock.Unlock() }, nil
}

func saveSession(filename, id string) error {
	if filename == "" {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(filename), ".session-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(id)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filename)
}

func loadSession(filename string) (string, error) {
	if filename == "" {
		return "", nil
	}
	f, err := os.Open(filename)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("cannot read local session checkpoint")
	}
	defer f.Close()
	var id string
	b, err := io.ReadAll(io.LimitReader(f, 8192))
	if err != nil || len(b) >= 8192 || json.Unmarshal(b, &id) != nil || id == "" || len(id) > 1024 {
		return "", errors.New("invalid local session checkpoint")
	}
	return id, nil
}

// Build a fresh process environment. In particular, do not forward CLI
// context, workspace credentials, runtime credentials, or loader overrides.
func (cfg Config) environment(home, executable string) ([]string, error) {
	if cfg.Policy.AgentHome != "" {
		var err error
		home, err = resolveDir(cfg.Policy.AgentHome)
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, errors.New("cannot prepare local agent home")
	}
	bin, err := os.Executable()
	if err != nil {
		return nil, errors.New("cannot locate lbctl")
	}
	path := []string{filepath.Dir(bin), filepath.Dir(executable)}
	for _, item := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(item) {
			path = append(path, item)
		}
	}
	env := []string{"HOME=" + home, "USERPROFILE=" + home, "PATH=" + strings.Join(path, string(os.PathListSeparator)), "LBCTL_BIN=" + bin}
	// A private Core CA must also be available to nested lbctl run callbacks.
	// Forward only public trust paths, never client credentials or proxy settings.
	for _, k := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR", "SystemRoot", "WINDIR", "LANG", "LC_ALL", "TMP", "TMPDIR", "TEMP"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	for _, k := range []string{"LBCTL_RUN_TOKEN", "LBCTL_RUN_URL", "LBCTL_RUN_ID", "LBCTL_RUN_DIR", "LBCTL_RUN_SKILL"} {
		if v := cfg.Env[k]; v != "" {
			env = append(env, k+"="+v)
		}
	}
	extra, err := applyProvider(cfg, home)
	if err != nil {
		return nil, err
	}
	return append(env, extra...), nil
}

func (cfg Config) redact(s string) string {
	if secret := cfg.Env["LBCTL_RUN_TOKEN"]; secret != "" {
		return strings.ReplaceAll(s, secret, "[redacted]")
	}
	return s
}

func (cfg Config) emitText(s string) error {
	if s == "" {
		return nil
	}
	return cfg.Emit("message.delta", map[string]any{"content": s})
}

// Run owns exactly one process. Completion, errors and cancellation are
// returned to the daemon, which owns the single terminal run event.
func Run(ctx context.Context, cfg Config) error {
	// Hold just the possible prefix of a token split over multiple chunks.
	secret := cfg.Env["LBCTL_RUN_TOKEN"]
	if len(secret) > 4096 {
		return errors.New("invalid run token length")
	}
	emit := cfg.Emit
	pending := ""
	if emit != nil && secret != "" {
		cfg.Emit = func(kind string, data map[string]any) error {
			if kind == "message.delta" {
				content, _ := data["content"].(string)
				text := cfg.redact(pending + content)
				n := min(len(text), len(secret)-1)
				for n > 0 && text[len(text)-n:] != secret[:n] {
					n--
				}
				pending = strings.Clone(text[len(text)-n:])
				if len(text) == n {
					return nil
				}
				data["content"] = text[:len(text)-n]
			}
			return emit(kind, data)
		}
	}
	err := run(ctx, cfg, nil)
	if err == nil && pending != "" {
		return emit("message.delta", map[string]any{"content": pending})
	}
	return err
}

func run(ctx context.Context, cfg Config, probe *Options) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if (probe == nil && cfg.Emit == nil) || len(cfg.Prompt) > maxFrame {
		return errors.New("invalid harness configuration")
	}
	exe, dir, err := resolve(cfg.Policy, cfg.Spec, cfg.Dir)
	if err != nil {
		return err
	}
	cfg.Dir = dir
	if cfg.Selection != (Selection{}) || probe != nil {
		if err := cfg.validateSelection(probe != nil); err != nil {
			return err
		}
	}
	if probe != nil && cfg.Spec.ID == "codex" && cfg.Spec.Command == "codex-acp" {
		probe.Providers = codexProviders(cfg.Policy.AgentHome)
	}
	servers, err := cfg.servers()
	if err != nil {
		return err
	}
	if cfg.Spec.Protocol == "line-v1" && len(servers) != 0 {
		return errors.New("line-v1 does not support MCP")
	}
	home, checkpoint, release, err := cfg.state(exe, dir)
	if err != nil {
		return err
	}
	defer release()
	cmd := exec.Command(exe, cfg.Spec.Args...)
	cmd.Dir = dir
	cmd.Env, err = cfg.environment(home, exe)
	if err != nil {
		return err
	}
	if probe != nil && cfg.Spec.ID == "opencode" {
		// Avoid empty entries in the machine owner's OpenCode session list.
		cmd.Env = append(cmd.Env, "OPENCODE_DB=:memory:")
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return errors.New("cannot prepare harness input")
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return errors.New("cannot prepare harness output")
	}
	defer stdout.Close()
	configureProcess(cmd)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return errors.New("cannot start authorized harness executable")
	}
	stop, err := ownProcess(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	var waited bool
	defer func() {
		stop()
		if !waited {
			_ = cmd.Wait()
		}
	}()
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	frames := make(chan frame)
	var reader io.Reader = stdout
	if probe != nil {
		reader = io.LimitReader(stdout, 4<<20)
	}
	go readFrames(readCtx, reader, frames)
	if cfg.Spec.Protocol == "line-v1" {
		if err := write(ctx, stdin, append([]byte(cfg.Prompt), '\n')); err != nil {
			return err
		}
		_ = stdin.Close()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case f := <-frames:
				if errors.Is(f.err, io.EOF) {
					done := make(chan error, 1)
					go func() { done <- cmd.Wait() }()
					waited = true
					select {
					case err := <-done:
						if err != nil {
							return errors.New("line harness exited unsuccessfully")
						}
						return ctx.Err()
					case <-ctx.Done():
						stop()
						<-done
						return ctx.Err()
					}
				}
				if f.err != nil {
					return f.err
				}
				if err := cfg.emitText(string(f.data) + "\n"); err != nil {
					return err
				}
			}
		}
	}
	client := acp{cfg: cfg, stdin: stdin, frames: frames}
	defer func() {
		if ctx.Err() != nil && client.session != "" {
			grace, done := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer done()
			_ = client.send(grace, map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": client.session}})
			_ = stdin.Close()
			select {
			case <-frames:
			case <-grace.Done():
			}
		}
	}()
	if err := client.run(ctx, checkpoint, servers, probe); err != nil {
		return err
	}
	client.session = "" // The prompt completed. Cancellation now only affects shutdown.

	// The final ACP response can precede the agent's session checkpoint.
	// Close input and let it flush on EOF before reaping its process tree.
	_ = stdin.Close()
	budget := 2 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		// Core rounds the wire deadline up to whole seconds. Keep that
		// rounding margin and time to report completion on the socket.
		budget = min(budget, time.Until(deadline)-time.Second-100*time.Millisecond)
		if budget <= 0 {
			return ctx.Err()
		}
	}
	grace, finish := context.WithTimeout(ctx, budget)
	defer finish()
	interrupt := context.AfterFunc(grace, stop)
	defer interrupt()
	for {
		select {
		case f := <-frames:
			if f.err != nil {
				// end_turn already established the result. Do not replay it
				// or turn an exit status during shutdown into a failed turn.
				waited = true
				_ = cmd.Wait()
				return ctx.Err()
			}
		case <-grace.Done():
			return ctx.Err()
		}
	}
}

type frame struct {
	data []byte
	err  error
}

func readFrames(ctx context.Context, r io.Reader, out chan<- frame) {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 64*1024), maxFrame)
	for s.Scan() {
		select {
		case out <- frame{data: append([]byte(nil), s.Bytes()...)}:
		case <-ctx.Done():
			return
		}
	}
	err := io.EOF
	if s.Err() != nil {
		err = errors.New("cannot read bounded harness frame")
	}
	select {
	case out <- frame{err: err}:
	case <-ctx.Done():
	}
}

func write(ctx context.Context, w io.Writer, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { _, err := w.Write(data); done <- err }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		if err != nil {
			return errors.New("cannot write harness frame")
		}
		return nil
	}
}
