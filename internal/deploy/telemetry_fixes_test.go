package deploy

import (
	"context"
	"errors"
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

func TestFailedSourceBuild(t *testing.T) {
	for output, want := range map[string]string{
		"  × Failed to build `bcrypt==5.1.0`\n  ├─▶ The build backend returned an error": "bcrypt",
		"  × Failed to download and build `argon2-cffi-bindings==26.2.0`":                "argon2-cffi-bindings",
		"  × Failed to build `Tiktoken @ https://example.test/tiktoken-0.14.0.tar.gz`":   "tiktoken",
		"  × Failed to build `langbot==4.11.9`":                                          "",
		"error: HTTP status client error (403 Forbidden)":                                "",
		// Only the tail of a long build log is captured; uv's closing help line names the package.
		"      hint: This usually indicates a problem with the package or the build\n      environment.\n  help: `tiktoken` (v0.14.0) was included because `langbot` (v4.11.9) depends\n        on `tiktoken`": "tiktoken",
		"  help: `httpx` (v0.28.1) was included because `langbot` (v4.11.9) depends on `httpx`\n  Caused by: connection reset":                                                                                 "",
	} {
		if got := failedSourceBuild(output); got != want {
			t.Errorf("failedSourceBuild(%q) = %q, want %q", output, got, want)
		}
	}
}

// A dependency's newest release ships no wheel for this platform (bcrypt 5.1.0
// on Intel macOS, tiktoken 0.14.0 below glibc 2.28) and uv cannot build it.
// The install must retry with that package restricted to wheels.
func TestPrepareNativeFallsBackToWheelsWhenSourceBuildFails(t *testing.T) {
	root, record := fakeUVInstall(t, `case "$*" in
  pip*--only-binary\ tiktoken*) exit 0;;
  pip*--only-binary\ bcrypt*) echo '  × Failed to build `+"`tiktoken==0.14.0`"+`' >&2; echo '      error: can'"'"'t find Rust compiler' >&2; exit 1;;
  pip*) echo '  × Failed to build `+"`bcrypt==5.1.0`"+`' >&2; echo '      error: can'"'"'t find Rust compiler' >&2; exit 1;;
esac
exit 0
`)
	if err := PrepareNative(context.Background(), root, &record, io.Discard); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(filepath.Join(root, "calls.log"))
	log := string(calls)
	if strings.Count(log, "pip install") != 3 || !strings.Contains(log, "--only-binary bcrypt --only-binary tiktoken langbot==4.11.8") || strings.Contains(log, "tuna") {
		t.Fatalf("expected wheel-only retries on the same index:\n%s", log)
	}
}

// When no release has a wheel for this platform (cryptography>=50 on Intel
// macOS), report the build failure with what to do instead of uv's resolver
// error, and do not repeat the doomed build on other indexes.
func TestPrepareNativeExplainsUnbuildableDependency(t *testing.T) {
	root, record := fakeUVInstall(t, `case "$*" in
  pip*--only-binary\ bcrypt\ --only-binary\ cryptography*) echo '  × No solution found when resolving dependencies:' >&2; echo '      and cryptography>=50.0.0 has no usable wheels' >&2; exit 1;;
  pip*--only-binary\ bcrypt*) echo '  × Failed to build `+"`cryptography==51.0.0`"+`' >&2; echo '      error: can'"'"'t find Rust compiler' >&2; exit 1;;
  pip*) echo '  × Failed to build `+"`bcrypt==5.1.0`"+`' >&2; echo '      error: can'"'"'t find Rust compiler' >&2; exit 1;;
esac
exit 0
`)
	record.PyPIIndexSource = ""
	err := PrepareNative(context.Background(), root, &record, io.Discard)
	if err == nil || !errors.Is(err, ErrNativeDependency) || !strings.Contains(err.Error(), "find Rust compiler") || !strings.Contains(err.Error(), "cryptography has no prebuilt wheel") || !strings.Contains(err.Error(), "--driver docker") {
		t.Fatalf("want build error with guidance, got %v", err)
	}
	calls, _ := os.ReadFile(filepath.Join(root, "calls.log"))
	if strings.Count(string(calls), "pip install") != 3 {
		t.Fatalf("a build failure must not be retried on other indexes:\n%s", calls)
	}
}
