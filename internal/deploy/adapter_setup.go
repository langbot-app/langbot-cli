package deploy

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/langbot-app/langbot-cli/internal/result"
)

// The browser selects local IDs. Package names, versions and executables are
// controlled by this release of lbctl, never by Core or the current project.
var runtimeAdapters = map[string]struct{ command, version string }{
	"codex":       {"codex-acp", "2.18.0"},
	"claude-code": {"claude-agent-acp", "0.119.2"},
}

func adapterExecutable(dir, command string) string {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(root) {
		return ""
	}
	path, err := filepath.EvalSymlinks(filepath.Join(root, "node_modules", ".bin", command))
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return ""
	}
	return path
}

// ManagedRuntimeAdapter discovers an existing install without granting access.
func ManagedRuntimeAdapter(profileDir, id string) string {
	spec, ok := runtimeAdapters[id]
	if !ok || runtime.GOOS == "windows" {
		return ""
	}
	root := filepath.Join(profileDir, "adapters")
	dir := filepath.Join(root, id+"-"+spec.version)
	for _, path := range []string{root, dir} {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return ""
		}
	}
	return adapterExecutable(dir, spec.command)
}

// PrepareRuntimeAdapters installs only the missing adapters explicitly selected
// during setup. Publish each complete version atomically for offline restarts.
func PrepareRuntimeAdapters(ctx context.Context, profileDir string, ids []string) (map[string]string, error) {
	paths := make(map[string]string)
	for _, id := range ids {
		if _, ok := runtimeAdapters[id]; !ok || runtime.GOOS == "windows" {
			return nil, result.New("input", "Unsupported local adapter")
		}
	}
	for _, id := range ids {
		if path := ManagedRuntimeAdapter(profileDir, id); path != "" {
			paths[id] = path
			continue
		}
		spec := runtimeAdapters[id]
		root := filepath.Join(profileDir, "adapters")
		if !filepath.IsAbs(profileDir) || privateDir(root) != nil {
			return nil, result.New("permission", "Expected a private adapter directory")
		}
		dir := filepath.Join(root, id+"-"+spec.version)
		if err := installAdapter(ctx, dir, spec.command, spec.version); err != nil {
			return nil, err
		}
		paths[id] = ManagedRuntimeAdapter(profileDir, id)
		if paths[id] == "" {
			return nil, result.New("permission", "Invalid local adapter")
		}
	}
	return paths, nil
}

func installAdapter(ctx context.Context, dir, command, version string) error {
	stage, err := os.MkdirTemp(filepath.Dir(dir), ".install-")
	if err != nil {
		return result.New("permission", "Cannot prepare adapter directory")
	}
	defer os.RemoveAll(stage)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	pkg := "@agentclientprotocol/" + command + "@" + version
	cmd := exec.CommandContext(ctx, "npm", "install", "--prefix", stage, "--ignore-scripts",
		"--no-audit", "--no-fund", "--no-save", "--engine-strict", "--global=false", pkg)
	cmd.Dir = stage
	// npm diagnostics can include private registry details. Never forward them to Core.
	if err := cmd.Run(); err != nil {
		return result.New("precondition", fmt.Sprintf("Cannot install %s (%v). Check Node.js 22+, npm and registry access, then retry setup", pkg, err))
	}
	if adapterExecutable(stage, command) == "" || os.Rename(stage, dir) != nil {
		return result.New("precondition", "Cannot activate the private "+command+" adapter")
	}
	return nil
}
