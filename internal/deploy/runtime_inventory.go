package deploy

import (
	"context"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/gofrs/flock"
)

// Keep valid pins even if a different copy appears earlier on PATH. Only
// locally discovered built-ins are eligible for a new grant.
func updateAutoGrants(state *pairingState, programs []PairedProgram) bool {
	if !state.Auto {
		return false
	}
	changed := false
	for _, p := range programs {
		if p.Detected != "" && !p.Approved && !state.Denied[p.ID] {
			state.Grants[p.ID] = nativeGrant{Executable: p.Detected, Digest: p.Digest}
			changed = true
		}
	}
	return changed
}

// Serialize with trust/revoke, re-reading the deny list under the same lock.
func persistAutoGrants(path string, candidate pairingState) bool {
	dir := filepath.Dir(path)
	lock := flock.New(filepath.Join(dir, ".settings.lock"))
	if ok, err := lock.TryLock(); err != nil || !ok {
		return false
	}
	defer lock.Unlock()
	state, err := readPairing(path)
	if err != nil || !state.Auto || state.Pairing != candidate.Pairing || state.Endpoint != candidate.Endpoint {
		return false
	}
	if !updateAutoGrants(&state, pairedPrograms(dir, state.Grants)) {
		return false
	}
	return savePairing(path, state) == nil
}

type adapterAttempt struct {
	done  chan struct{}
	next  time.Time
	delay time.Duration
}
type adapterQueue struct {
	dir      string
	attempts map[string]*adapterAttempt
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

func newAdapterQueue(ctx context.Context, dir string) *adapterQueue {
	child, cancel := context.WithCancel(ctx)
	return &adapterQueue{dir: dir, ctx: child, cancel: cancel, attempts: make(map[string]*adapterAttempt)}
}
func (q *adapterQueue) stop() { q.cancel(); q.wg.Wait() }

// Installation is best-effort. No network work is done by the discovery tick.
// Failed installs retry after one minute, backing off to 30 minutes.
func (q *adapterQueue) ensure(state pairingState, programs []PairedProgram) {
	if !state.Auto || runtime.GOOS == "windows" {
		return
	}
	for _, p := range programs {
		a := q.attempts[p.ID]
		if a != nil {
			select {
			case <-a.done:
			default:
				continue
			}
		}
		if !p.MissingAdapter || state.Denied[p.ID] {
			delete(q.attempts, p.ID)
			continue
		}
		if !onPath("node") || !onPath("npm") {
			continue
		}
		delay := time.Minute
		if a != nil {
			if time.Now().Before(a.next) {
				continue
			}
			delay = min(2*a.delay, 30*time.Minute)
		}
		next := &adapterAttempt{done: make(chan struct{}), delay: delay}
		q.attempts[p.ID] = next
		q.wg.Go(func() {
			defer close(next.done)
			_, _ = PrepareRuntimeAdapters(q.ctx, q.dir, []string{p.ID})
			next.next = time.Now().Add(delay)
		})
	}
}
