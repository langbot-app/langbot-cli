package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"time"

	"github.com/gofrs/flock"
	"github.com/langbot-app/langbot-cli/internal/edge"
	"github.com/langbot-app/langbot-cli/internal/harness"
	"github.com/langbot-app/langbot-cli/internal/result"
)

// Only local approvals are persisted. The supervisor derives the endpoint,
// workspace directories and launch arguments independently of the caller.
type nativeGrant struct {
	Executable string `json:"executable"`
	Digest     string `json:"digest"`
}

const localApprovals = ".runtime-approvals.json"

func privateFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return nil, errors.New("expected a private regular file")
	}
	f, err := openNativeFileNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, errors.New("local file changed")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != actual.Size() || actual.Size() > limit {
		return nil, errors.New("could not read private local file")
	}
	return data, nil
}

func readGrants(dir string) (map[string]nativeGrant, error) {
	data, err := privateFile(filepath.Join(dir, localApprovals), 64<<10)
	grants := map[string]nativeGrant{}
	if errors.Is(err, os.ErrNotExist) {
		return grants, nil
	}
	if err != nil || json.Unmarshal(data, &grants) != nil || grants == nil {
		return nil, result.New("precondition", "Invalid native Runtime approvals. Check the instance file and its permissions")
	}
	return grants, nil
}

// Discovery inspects PATH without starting any programs. Only the owner's
// interactive CLI can persist a newly resolved executable as a grant.
func discover(spec harness.Spec, dir string) (nativeGrant, error) {
	path, err := exec.LookPath(spec.Command)
	if err != nil || !filepath.IsAbs(path) {
		return nativeGrant{}, result.New("precondition", "Install "+spec.Command+" on the local PATH first")
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return nativeGrant{}, err
	}
	digest, err := harness.Digest(spec)
	if err != nil {
		return nativeGrant{}, err
	}
	grant := nativeGrant{path, digest}
	if !grant.valid(spec, dir) {
		return nativeGrant{}, result.New("permission", "Expected an executable ACP program")
	}
	return grant, nil
}

func (g nativeGrant) valid(s harness.Spec, dir string) bool {
	p := harness.Policy{Root: dir, Trusted: map[string]string{s.ID: g.Digest}, Executables: map[string]string{s.Command: g.Executable}}
	return harness.Validate(p, s, dir) == nil
}

// LocalRuntime inspects or edits the machine owner's native approvals.
// Neither discovery nor changes require a live Core or a management context.
func LocalRuntime(ctx context.Context, dir, action, id string, yes bool) (any, error) {
	record, err := (Store{Dir: dir}).Read()
	if err != nil {
		return nil, err
	}
	if record.Driver != DriverNative || record.Uninstalled || record.MigratedTo != "" {
		return nil, result.New("precondition", "Select an installed native instance. For a separate runtime use --policy")
	}
	if yes {
		lock := flock.New(filepath.Join(dir, ".runtime.lock"))
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		locked, err := lock.TryLockContext(wait, 50*time.Millisecond)
		if err != nil || !locked {
			return nil, result.New("precondition", "Local Runtime approvals are busy")
		}
		defer lock.Unlock()
	}
	grants, err := readGrants(dir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, localApprovals)
	if action == "local" {
		rows := pairedPrograms(dir, grants)
		return map[string]any{"runtime_id": "local", "instance": dir, "native_running": NativeRunning(dir), "harnesses": rows}, nil
	}
	var spec harness.Spec
	for _, s := range harness.Builtins() {
		if s.ID == id {
			spec = s
			break
		}
	}
	if spec.ID == "" || (action != "trust" && action != "revoke") {
		return nil, result.New("input", "Choose a built-in from lbctl runtime local")
	}
	grant, exists := grants[id]
	if action == "trust" {
		grant, err = discover(spec, dir)
		if err != nil {
			return nil, err
		}
		grants[id] = grant
	} else {
		if !exists {
			return nil, result.New("precondition", "No local approval for this harness")
		}
		delete(grants, id)
	}
	if yes {
		data, err := json.MarshalIndent(grants, "", "  ")
		if err != nil {
			return nil, err
		}
		if err = writeAtomic(path, append(data, '\n'), 0600); err != nil {
			return nil, err
		}
	}
	return map[string]any{"action": action, "runtime_id": "local", "instance": dir, "harness": spec, "executable": grant.Executable, "digest": grant.Digest, "saved": yes}, nil
}

func nativeEdge(dir string, port int) (*edge.Runtime, error) {
	grants, err := readGrants(dir)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0022 != 0) {
		return nil, errors.New("the instance directory must not be writable by other users")
	}

	key, err := privateFile(LocalKeyPath(dir), 4096)
	if err != nil || len(key) == 0 {
		return nil, errors.New("local API authentication unavailable")
	}
	r := managedRuntime(dir, grants)
	if len(r.Policy.Trusted) > 0 {
		if err := prepareRuntimeDirs(r.Policy.Policy); err != nil {
			return nil, err
		}
	}
	r.ID, r.URL, r.Key = "local", fmt.Sprintf("http://127.0.0.1:%d", port), string(key)
	return &r, nil
}

func serveNativeEdge(ctx context.Context, r *edge.Runtime) (context.CancelFunc, <-chan struct{}) {
	child, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = r.Serve(child)
	}()
	return cancel, done
}

// Exactly one edge connection lives under the native instance lock. An empty
// grant set reports installation status only. Losing a grant cancels ongoing work.
func superviseLocal(ctx context.Context, dir string, port int, version string, log io.Writer, interval time.Duration) {
	var current *edge.Runtime
	var done <-chan struct{}
	var cancel context.CancelFunc
	stop := func() {
		if done != nil {
			cancel()
			<-done
			done = nil
		}
	}
	defer stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var warning string
	var retry time.Time
	for ctx.Err() == nil {
		next, err := nativeEdge(dir, port)
		if next != nil {
			next.Version = version
		}
		message := ""
		if err != nil {
			message = err.Error()
		}
		if message != warning && message != "" {
			fmt.Fprintln(log, "Local Runtime unavailable:", message)
		}
		warning = message
		if !reflect.DeepEqual(next, current) {
			stop()
			current = next
			retry = time.Time{}
		}
		if current != nil && done == nil && time.Now().After(retry) {
			cancel, done = serveNativeEdge(ctx, current)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-done:
			cancel()
			done = nil
			retry = time.Now().Add(30 * time.Second)
			if ctx.Err() == nil {
				fmt.Fprintln(log, "Local Runtime disconnected. Check Core compatibility and local authentication")
			}
		}
	}
}

func managedRuntime(dir string, grants map[string]nativeGrant) edge.Runtime {
	r := edge.Runtime{Detected: []string{}, MissingAdapters: []string{}}
	p := harness.Policy{
		Root:       filepath.Join(dir, "runtime-work"),
		SessionDir: filepath.Join(dir, "runtime-sessions"),
		AgentHome:  filepath.Join(dir, "runtime-home"),
		Trusted:    map[string]string{}, Executables: map[string]string{},
	}
	for _, program := range pairedPrograms(dir, grants) {
		if program.Approved {
			p.Trusted[program.ID] = grants[program.ID].Digest
			p.Executables[program.Command] = program.Pinned
		}
		if program.Approved || program.Detected != "" {
			r.Detected = append(r.Detected, program.ID)
		} else if program.MissingAdapter {
			r.MissingAdapters = append(r.MissingAdapters, program.ID)
		}
	}
	r.Policy = edge.Policy{Policy: p}
	return r
}

func prepareRuntimeDirs(p harness.Policy) error {
	for _, path := range []string{p.Root, p.SessionDir, p.AgentHome} {
		if err := privateDir(path); err != nil {
			return err
		}
	}
	return nil
}

func privateDir(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return errors.New("cannot prepare Runtime directories")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return errors.New("expected private Runtime directories")
	}
	return nil
}
