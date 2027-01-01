package deploy

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPrepareRuntimeAdaptersLocalChoice(t *testing.T) {
	dir := t.TempDir()
	if _, err := PrepareRuntimeAdapters(context.Background(), dir, []string{"--registry=override"}); err == nil {
		t.Fatal("unexpected adapter accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "adapters")); !os.IsNotExist(err) {
		t.Fatal("unexpected installation")
	}
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX executable")
	}
	bin := t.TempDir()
	// A fake npm only recognizes the private, pinned, script-free install.
	script := `#!/bin/sh
set -eu
test "$1" = install
test "$2" = --prefix
test "$PWD" -ef "$3"
test "$4" = --ignore-scripts
test "$9" = --global=false
test "${10}" = @agentclientprotocol/codex-acp@2.18.0
mkdir -p node_modules/.bin
echo test >node_modules/.bin/codex-acp
chmod 700 node_modules/.bin/codex-acp
`
	if err := os.WriteFile(filepath.Join(bin, "npm"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := PrepareRuntimeAdapters(context.Background(), dir, []string{"claude-code"}); err == nil {
		t.Fatal("installer failure ignored")
	}
	entries, err := os.ReadDir(filepath.Join(dir, "adapters"))
	if err != nil || len(entries) != 0 {
		t.Fatal("incomplete install was retained", err)
	}
	paths, err := PrepareRuntimeAdapters(context.Background(), dir, []string{"codex"})
	if err != nil || len(paths) != 1 || paths["codex"] == "" || paths["codex"] != ManagedRuntimeAdapter(dir, "codex") {
		t.Fatal(paths, err)
	}
	t.Setenv("PATH", "")
	if _, err = PrepareRuntimeAdapters(context.Background(), dir, []string{"codex"}); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(paths["codex"]); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(bin, "npm"), paths["codex"]); err != nil {
		t.Fatal(err)
	}
	if ManagedRuntimeAdapter(dir, "codex") != "" {
		t.Fatal("trusted an external symlink")
	}
}
