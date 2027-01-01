package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"time"

	"github.com/gofrs/flock"
	"github.com/langbot-app/langbot-cli/internal/edge"
	"github.com/langbot-app/langbot-cli/internal/harness"
	"github.com/langbot-app/langbot-cli/internal/result"
)

// PairedProgram is a local preview. Core receives IDs grouped by availability.
type PairedProgram struct {
	ID             string   `json:"id"`
	Command        string   `json:"command"`
	Args           []string `json:"args"`
	Detected       string   `json:"detected"`
	Pinned         string   `json:"pinned"`
	Digest         string   `json:"digest,omitempty"`
	Approved       bool     `json:"approved"`
	MissingAdapter bool     `json:"missing_adapter,omitempty"`
	Denied         bool     `json:"denied,omitempty"`
}

type PairOptions struct {
	setup                                        *SetupOptions
	Action, Profile, Endpoint, Code, Version, ID string
	Yes                                          bool
	Select                                       func([]PairedProgram) ([]string, error)
	Ready                                        func(id string)
}

type pairingState struct {
	Auto   bool            `json:"auto,omitempty"`
	Denied map[string]bool `json:"denied,omitempty"`
	edge.Pairing
	Endpoint string                 `json:"endpoint"`
	Grants   map[string]nativeGrant `json:"grants"`
}

func pairedDir(name string) (string, error) {
	if !instanceNamePattern.MatchString(name) || !filepath.IsLocal(name) {
		return "", result.New("input", "Use a local runtime profile name with letters, digits, _ or -")
	}
	home, err := Home()
	if err != nil || os.MkdirAll(home, 0700) != nil {
		return "", result.New("precondition", "Cannot open the lbctl home directory")
	}
	info, err := os.Stat(home)
	if err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0022 != 0 {
		return "", result.New("permission", "The lbctl home must not be writable by other users")
	}
	root := filepath.Join(home, "paired")
	dir := filepath.Join(root, name)
	if privateDir(root) != nil || privateDir(dir) != nil {
		return "", result.New("permission", "Expected a private paired Runtime directory")
	}
	return dir, nil
}

func readPairing(path string) (pairingState, error) {
	var state pairingState
	raw, err := privateFile(path, 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return state, err
	}
	if err != nil || json.Unmarshal(raw, &state) != nil || !state.Valid() || state.Endpoint == "" || state.Grants == nil {
		return pairingState{}, result.New("precondition", "Invalid connection file. Check the profile and its permissions")
	}
	for id, denied := range state.Denied {
		if denied {
			delete(state.Grants, id)
		}
	}
	return state, nil
}

func pairedPrograms(dir string, grants map[string]nativeGrant) []PairedProgram {
	programs := []PairedProgram{}
	for _, spec := range harness.Builtins() {
		candidate, _ := discover(spec, dir)
		if candidate.Executable == "" && filepath.Base(filepath.Dir(dir)) == "paired" {
			if path := ManagedRuntimeAdapter(dir, spec.ID); path != "" {
				digest, err := harness.Digest(spec)
				local := nativeGrant{path, digest}
				if err == nil && local.valid(spec, dir) {
					candidate = local
				}
			}
		}
		pin := grants[spec.ID]
		program := PairedProgram{
			ID: spec.ID, Command: spec.Command, Args: spec.Args,
			Detected: candidate.Executable, Digest: candidate.Digest,
			Pinned: pin.Executable, Approved: pin.valid(spec, dir),
		}
		if program.Detected == "" && !program.Approved {
			if name := map[string]string{"codex": "codex", "claude-code": "claude"}[spec.ID]; name != "" {
				path, err := exec.LookPath(name)
				program.MissingAdapter = err == nil && filepath.IsAbs(path)
			}
		}
		programs = append(programs, program)
	}
	return programs
}

// Never discover again between showing the executable and pinning it.
func approve(grants map[string]nativeGrant, programs []PairedProgram, id string) error {
	for _, program := range programs {
		if program.ID == id && program.Detected != "" {
			grants[id] = nativeGrant{Executable: program.Detected, Digest: program.Digest}
			return nil
		}
	}
	return result.New("input", "Approve only detected built-in program IDs")
}

func savePairing(path string, state pairingState) error {
	raw, err := json.Marshal(state)
	if err != nil || len(raw) > 64<<10 || writeAtomic(path, append(raw, '\n'), 0600) != nil {
		return result.New("recovery_required", "Could not save the private connection. Verify the device in Core before pairing again")
	}
	return nil
}

func PairedRuntime(ctx context.Context, o PairOptions) (any, error) {
	dir, err := pairedDir(o.Profile)
	if err != nil {
		return nil, err
	}
	if o.Action == "unpair" && o.Yes {
		setupLock := flock.New(filepath.Join(dir, ".setup.lock"))
		if held, err := setupLock.TryLock(); err != nil || !held {
			return nil, result.New("precondition", "Setup is already running for this profile")
		}
		defer setupLock.Unlock()
	}
	if o.Action == "pair" || o.Action == "connect" {
		// Prevent duplicate foreground instances from displacing each other.
		foreground := flock.New(filepath.Join(dir, ".foreground.lock"))
		if ok, err := foreground.TryLock(); err != nil || !ok {
			return nil, result.New("precondition", "This paired runtime is already running")
		}
		defer foreground.Unlock()
	}
	path := filepath.Join(dir, "connection.json")
	state, report, err := changePairing(ctx, path, o)
	if err != nil {
		return nil, err
	}
	if o.Action == "pair" || o.Action == "connect" {
		if err = servePairing(ctx, path, state, o); err != nil {
			return nil, err
		}
		return map[string]any{"runtime_id": state.ID, "workspace_id": state.Workspace, "profile": o.Profile, "stopped": true}, nil
	}
	return report, nil
}

func changePairing(ctx context.Context, path string, o PairOptions) (pairingState, map[string]any, error) {
	dir := filepath.Dir(path)
	lock := flock.New(filepath.Join(dir, ".settings.lock"))
	if ok, err := lock.TryLock(); err != nil || !ok {
		return pairingState{}, nil, result.New("precondition", "This runtime profile is busy")
	}
	defer lock.Unlock()
	state, err := readPairing(path)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return pairingState{}, nil, err
	}
	if missing && o.Action != "pair" && o.Action != "setup" {
		return pairingState{}, nil, result.New("precondition", "No paired runtime in this profile. Use lbctl runtime pair")
	}
	programs := pairedPrograms(dir, state.Grants)
	saved := false
	switch o.Action {
	case "setup":
		state, err = setupPairing(ctx, path, state, missing, o, programs)
		return state, nil, err
	case "pair":
		if !missing {
			return pairingState{}, nil, result.New("precondition", "Profile already paired. Use runtime connect, a different --profile, or runtime unpair")
		}
		state.Grants = map[string]nativeGrant{}
		if o.Select != nil {
			ids, err := o.Select(programs)
			if err != nil {
				return pairingState{}, nil, err
			}
			for _, id := range ids {
				if err = approve(state.Grants, programs, id); err != nil {
					return pairingState{}, nil, err
				}
			}
		}
		if prepareRuntimeDirs(managedRuntime(dir, state.Grants).Policy.Policy) != nil {
			return pairingState{}, nil, result.New("permission", "Expected private Runtime directories")
		}
		state.Endpoint, state.Pairing, err = edge.ExchangePairing(ctx, o.Endpoint, o.Code)
		if err != nil {
			return pairingState{}, nil, err
		}
		saved = true
	case "trust", "revoke":
		if o.Action == "trust" {
			delete(state.Denied, o.ID)
			if err = approve(state.Grants, programs, o.ID); err != nil {
				return pairingState{}, nil, err
			}
		} else {
			if state.Auto {
				if !slices.ContainsFunc(programs, func(p PairedProgram) bool { return p.ID == o.ID }) {
					return pairingState{}, nil, result.New("input", "Choose a built-in program")
				}
				if state.Denied == nil {
					state.Denied = map[string]bool{}
				}
				state.Denied[o.ID] = true
			} else if _, ok := state.Grants[o.ID]; !ok {
				return pairingState{}, nil, result.New("precondition", "No local approval for this harness")
			}
			delete(state.Grants, o.ID)
		}
		saved = o.Yes
	case "unpair":
		if o.Yes && removeRuntimeLogin(ctx, dir) != nil {
			return pairingState{}, nil, result.New("recovery_required", "Could not remove the login service. Check the service and retry runtime unpair")
		}
		if o.Yes && os.Remove(path) != nil {
			return pairingState{}, nil, result.New("precondition", "Could not remove the local connection")
		}
	case "connect", "paired":
	default:
		return pairingState{}, nil, result.New("input", "Unknown runtime operation")
	}
	if saved {
		if err := savePairing(path, state); err != nil {
			return pairingState{}, nil, err
		}
		programs = pairedPrograms(dir, state.Grants)
	}
	for i := range programs {
		programs[i].Denied = state.Denied[programs[i].ID]
	}
	report := map[string]any{"auto": state.Auto, "profile": o.Profile, "runtime_id": state.ID, "workspace_id": state.Workspace, "action": o.Action, "saved": saved, "harnesses": programs}
	if o.ID != "" {
		report["id"] = o.ID
	}
	if o.Action == "unpair" {
		report["removed"] = o.Yes
		report["saved"] = o.Yes
	}
	return state, report, nil
}

// Setup profiles follow the local built-ins. Pairing-code profiles keep
// their original explicit grants. Neither gets launch commands from Core.
func servePairing(ctx context.Context, path string, state pairingState, o PairOptions) error {
	dir := filepath.Dir(path)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	adapters := newAdapterQueue(ctx, dir)
	defer adapters.stop()
	for {
		r := managedRuntime(dir, state.Grants)
		var reload chan struct{}
		if state.Auto {
			reload = make(chan struct{})
			r.ReloadWhenIdle = reload
			// Do not admit new work against a revoked discovery while
			// earlier, unrelated turns are still draining.
			current := state
			r.AllowStart = func(id string) bool {
				fresh, err := readPairing(path)
				return err == nil && fresh.Pairing == current.Pairing && fresh.Endpoint == current.Endpoint && !fresh.Denied[id] && fresh.Grants[id].Executable != "" && fresh.Grants[id] == current.Grants[id]
			}
			adapters.ensure(state, pairedPrograms(dir, state.Grants))
		}
		reloading := false
		if prepareRuntimeDirs(r.Policy.Policy) != nil {
			return result.New("permission", "Expected private Runtime directories")
		}
		r.ID, r.Workspace, r.URL, r.Key, r.Version = state.ID, state.Workspace, state.Endpoint, state.Credential, o.Version
		if o.Ready != nil {
			r.OnReady = func() { o.Ready(r.ID) }
		}
		child, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- r.Serve(child) }()
	wait:
		for {
			select {
			case err := <-done:
				cancel()
				if err == nil && reloading && ctx.Err() == nil {
					state, err = readPairing(path)
					if errors.Is(err, os.ErrNotExist) {
						return nil
					}
					if err == nil {
						break wait
					}
				}
				return err
			case <-ctx.Done():
				cancel()
				<-done
				return nil
			case <-ticker.C:
				next, err := readPairing(path)
				same := err == nil && next.Auto && state.Auto && next.Pairing == state.Pairing && next.Endpoint == state.Endpoint
				if same {
					if reloading {
						continue
					}
					programs := pairedPrograms(dir, next.Grants)
					adapters.ensure(next, programs)
					if updateAutoGrants(&next, programs) {
						if !persistAutoGrants(path, next) {
							continue
						}
					}
				}
				if err == nil && reflect.DeepEqual(next, state) {
					now := managedRuntime(dir, next.Grants)
					if reflect.DeepEqual(now.Policy, r.Policy) && reflect.DeepEqual(now.Detected, r.Detected) && reflect.DeepEqual(now.MissingAdapters, r.MissingAdapters) {
						continue
					}
				}
				if same {
					close(reload)
					reloading = true
					continue
				}
				cancel()
				<-done
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				if err != nil {
					return err
				}
				state = next
				break wait
			}
		}
	}
}
