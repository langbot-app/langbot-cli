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

func fakeUVInstall(t *testing.T, script string) (string, Record) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fake uv")
	}
	root := t.TempDir()
	tools := filepath.Join(root, "tools")
	uvDir := filepath.Join(tools, "uv", UVVersion)
	if err := os.MkdirAll(uvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := "#!/bin/sh\nLOG=" + filepath.Join(root, "calls.log") + "\necho \"$*\" >> \"$LOG\"\n" + script
	if err := os.WriteFile(filepath.Join(uvDir, "uv"), []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	record := Record{CoreVersion: "v4.11.8", PyPIIndexSource: "explicit", PythonMirror: "https://example.test/python", PyPIIndex: "https://mirrors.aliyun.com/pypi/simple", ToolsDir: tools}
	return root, record
}

func TestPrepareNativeRetriesTransientWindowsFileLock(t *testing.T) {
	oldDelay := nativeRetryDelay
	nativeRetryDelay = time.Millisecond
	defer func() { nativeRetryDelay = oldDelay }()
	root, record := fakeUVInstall(t, `case "$1" in pip)
  if [ ! -f "$LOG.locked" ]; then touch "$LOG.locked"; echo 'error: Failed to install: websockets-15.0.1-cp312-cp312-win_amd64.whl' >&2; echo '  Caused by: 拒绝访问。 (os error -2147024891)' >&2; exit 2; fi;;
esac
exit 0
`)
	if err := PrepareNative(context.Background(), root, &record, io.Discard); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(filepath.Join(root, "calls.log"))
	if strings.Count(string(calls), "mirrors.aliyun.com") != 2 || strings.Contains(string(calls), "tuna") {
		t.Fatalf("expected same-index retry only:\n%s", calls)
	}
}

func TestPrepareNativeRetriesWhenEachAttemptLocksAnotherFile(t *testing.T) {
	oldDelay := nativeRetryDelay
	nativeRetryDelay = time.Millisecond
	defer func() { nativeRetryDelay = oldDelay }()
	root, record := fakeUVInstall(t, `case "$1" in pip)
  n=$(cat "$LOG.n" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$LOG.n"
  if [ $n -lt 4 ]; then echo "error: Failed to install: pkg$n-1.0-py3-none-any.whl" >&2; echo '  Caused by: 拒绝访问。 (os error -2147024891)' >&2; exit 2; fi;;
esac
exit 0
`)
	if err := PrepareNative(context.Background(), root, &record, io.Discard); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(filepath.Join(root, "calls.log"))
	if strings.Count(string(calls), "mirrors.aliyun.com") != 4 || strings.Contains(string(calls), "tuna") {
		t.Fatalf("expected four attempts on the same index:\n%s", calls)
	}
}

func TestPrepareNativeReportsPrimaryIndexFailure(t *testing.T) {
	root, record := fakeUVInstall(t, `case "$*" in
  *aliyun*) echo 'error: primary index broke: no matching distribution' >&2; exit 2;;
  *tuna*) echo 'error: HTTP status client error (403 Forbidden)' >&2; exit 2;;
esac
exit 0
`)
	err := PrepareNative(context.Background(), root, &record, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "primary index broke") || strings.Contains(err.Error(), "403") {
		t.Fatalf("want primary error, got %v", err)
	}
	calls, _ := os.ReadFile(filepath.Join(root, "calls.log"))
	if strings.Count(string(calls), "mirrors.aliyun.com") != 1 || strings.Contains(string(calls), "tuna") {
		t.Fatalf("explicit index failure must not try fallback:\n%s", calls)
	}
}
