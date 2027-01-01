package deploy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofrs/flock"
	"github.com/langbot-app/langbot-cli/internal/edge"
	"github.com/langbot-app/langbot-cli/internal/harness"
	"github.com/langbot-app/langbot-cli/internal/result"
)

type SetupOptions struct {
	Name                  string
	NoBrowser, Foreground bool
	Prompt                func(link, code string)
	Fallback              func()
}

func SetupRuntime(ctx context.Context, o PairOptions, setup SetupOptions) (any, error) {
	endpoint, err := edge.RuntimeEndpoint(o.Endpoint)
	if err != nil {
		return nil, err
	}
	if setup.Name == "" {
		setup.Name, _ = os.Hostname()
		if setup.Name == "" {
			setup.Name = "Runtime"
		}
	}
	setup.Name = strings.TrimSpace(setup.Name)
	if setup.Name == "" || utf8.RuneCountInString(setup.Name) > 64 || strings.IndexFunc(setup.Name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return nil, result.New("input", "Choose a machine name of up to 64 characters")
	}
	if setup.Prompt == nil {
		return nil, result.New("input", "An interactive verification link is required")
	}
	dir, err := pairedDir(o.Profile)
	if err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(dir, ".setup.lock"))
	if ok, err := lock.TryLock(); err != nil || !ok {
		return nil, result.New("precondition", "Setup is already running for this profile")
	}
	defer func() {
		if lock.Locked() {
			_ = lock.Unlock()
		}
	}()
	o.Action, o.Endpoint, o.setup = "setup", endpoint, &setup
	state, _, err := changePairing(ctx, filepath.Join(dir, "connection.json"), o)
	if err != nil {
		return nil, err
	}
	if running(dir) {
		return map[string]any{"profile": o.Profile, "runtime_id": state.ID, "already_running": true}, nil
	}
	if !setup.Foreground {
		err = startRuntimeLogin(ctx, dir)
		if err == nil {
			return map[string]any{"profile": o.Profile, "runtime_id": state.ID, "autostart": true}, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, errLoginCleanup) {
			return nil, result.New("recovery_required", "Check the existing login service before restarting this Runtime")
		}
		if setup.Fallback != nil {
			setup.Fallback()
		}
	}
	_ = lock.Unlock()
	o.Action, o.setup = "connect", nil
	return PairedRuntime(ctx, o)
}

func running(dir string) bool {
	lock := flock.New(filepath.Join(dir, ".foreground.lock"))
	ok, err := lock.TryLock()
	if ok {
		_ = lock.Unlock()
	}
	return err == nil && !ok
}

func setupPairing(ctx context.Context, path string, state pairingState, missing bool, o PairOptions, programs []PairedProgram) (pairingState, error) {
	dir := filepath.Dir(path)
	if !missing && state.Endpoint != o.Endpoint {
		return state, result.New("precondition", "Profile is paired with another Core. Choose a different --profile")
	}
	if missing {
		if prepareRuntimeDirs(managedRuntime(dir, nil).Policy.Policy) != nil {
			return state, result.New("permission", "Expected private Runtime directories")
		}
		info := edge.DeviceInventory{Name: o.setup.Name, Programs: []string{}, Installable: []string{}}
		for _, p := range programs {
			if p.Detected != "" {
				info.Programs = append(info.Programs, p.ID)
			} else if runtime.GOOS != "windows" && p.MissingAdapter && onPath("node") && onPath("npm") {
				info.Installable = append(info.Installable, p.ID)
			}
		}
		approval, err := edge.DeviceSetup(ctx, o.Endpoint, info, func(link, code string) {
			o.setup.Prompt(link, code)
			if !o.setup.NoBrowser {
				openDevicePage(ctx, link)
			}
		})
		if err != nil {
			return state, err
		}
		state = pairingState{Pairing: approval.Pairing, Endpoint: o.Endpoint, Grants: map[string]nativeGrant{}}
		for _, id := range approval.Programs {
			if slices.Contains(info.Installable, id) {
				state.Pending = append(state.Pending, id)
			} else if err := approve(state.Grants, programs, id); err != nil {
				return state, err
			}
		}
		// Approval consumes a one-time device code. Persist it before doing any
		// optional installation so an interrupted download can be retried.
		if err = savePairing(path, state); err != nil {
			return state, err
		}
	}
	if len(state.Pending) > 0 {
		if err := finishAdapters(ctx, dir, &state); err != nil {
			return state, err
		}
		if err := savePairing(path, state); err != nil {
			return state, err
		}
	}
	return state, nil
}

func finishAdapters(ctx context.Context, dir string, state *pairingState) error {
	for _, id := range state.Pending {
		if id != "codex" && id != "claude-code" {
			return result.New("input", "Invalid pending adapter")
		}
	}
	paths, err := PrepareRuntimeAdapters(ctx, dir, state.Pending)
	if err != nil {
		return err
	}
	for _, s := range harness.Builtins() {
		if !slices.Contains(state.Pending, s.ID) {
			continue
		}
		digest, err := harness.Digest(s)
		pin := nativeGrant{Executable: paths[s.ID], Digest: digest}
		if err != nil || !pin.valid(s, dir) {
			return result.New("permission", "Could not verify the prepared adapter. Repeat lbctl setup")
		}
		state.Grants[s.ID] = pin
	}
	state.Pending = nil
	return nil
}

func onPath(name string) bool {
	p, err := exec.LookPath(name)
	return err == nil && filepath.IsAbs(p)
}

func openDevicePage(ctx context.Context, link string) {
	for _, key := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if os.Getenv(key) != "" {
			return
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", link)
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32.exe", "url.dll,FileProtocolHandler", link)
	case "linux":
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return
		}
		cmd = exec.CommandContext(ctx, "xdg-open", link)
	default:
		return
	}
	// The terminal always has the manual URL, even if a browser cannot start.
	_ = cmd.Run()
}
