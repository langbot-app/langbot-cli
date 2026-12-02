package deploy

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNativeEnvironmentDropsForeignPython(t *testing.T) {
	t.Setenv("PYTHONPATH", "/other/venv/site-packages")
	t.Setenv("PYTHONHOME", "/other")
	for _, item := range NativeEnvironment(Record{DataDir: t.TempDir(), CoreVersion: "v4.11.9"}) {
		if strings.HasPrefix(item, "PYTHONPATH=") || strings.HasPrefix(item, "PYTHONHOME=") {
			t.Fatalf("leaked %s", item)
		}
	}
}

func TestPrepareNativeRunsUVOutsideCallerProject(t *testing.T) {
	root, record := fakeUVInstall(t, `pwd >> "$LOG.pwd"
exit 0
`)
	t.Chdir(t.TempDir())
	if err := PrepareNative(context.Background(), root, &record, io.Discard); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(record.ToolsDir)
	if err != nil {
		t.Fatal(err)
	}
	dirs, _ := os.ReadFile(filepath.Join(root, "calls.log.pwd"))
	for _, dir := range strings.Fields(string(dirs)) {
		if got, _ := filepath.EvalSymlinks(dir); got != want {
			t.Fatalf("uv ran in %s, want %s", dir, want)
		}
	}
	if len(dirs) == 0 {
		t.Fatal("uv was not called")
	}
}

func TestPrepareNativeRetriesHeldLauncher(t *testing.T) {
	oldDelay := nativeRetryDelay
	nativeRetryDelay = time.Millisecond
	defer func() { nativeRetryDelay = oldDelay }()
	root, record := fakeUVInstall(t, `case "$1" in pip)
  if [ ! -f "$LOG.locked" ]; then touch "$LOG.locked"; echo 'error: Failed to install: mcp-1.30.0-py3-none-any.whl (mcp==1.30.0)' >&2; echo '  Caused by: cannot open (os error -2147024786)' >&2; exit 2; fi;;
esac
exit 0
`)
	if err := PrepareNative(context.Background(), root, &record, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestNativeLibcProblem(t *testing.T) {
	for _, test := range []struct {
		name, getconf, ldd, want string
	}{
		{"centos7", "glibc 2.17\n", "ldd (GNU libc) 2.17", "2.17"},
		{"amazon2", "glibc 2.26\n", "", "2.26"},
		{"ubuntu1804", "glibc 2.27\n", "", ""},
		{"debian13", "glibc 2.41\n", "", ""},
		{"alpine", "", "musl libc (x86_64)\nVersion 1.2.5", "musl"},
		{"glibc with musl tools", "glibc 2.39\n", "musl libc (x86_64)", ""},
		{"unknown", "", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := nativeLibcProblem(test.getconf, test.ldd)
			if test.want == "" && err != nil || test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
				t.Fatalf("got %v, want %q", err, test.want)
			}
		})
	}
}

func TestNativeStopAndRemoveWithoutSystemdUnit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\necho 'Unit not loaded.' >&2\nexit 5\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	record := Record{DeploymentID: "local-missing", ServiceManager: "systemd-user"}
	if err := NativeStop(context.Background(), t.TempDir(), record); err != nil {
		t.Fatal(err)
	}
	if err := RemoveNativeService(context.Background(), record); err != nil {
		t.Fatal(err)
	}
}
