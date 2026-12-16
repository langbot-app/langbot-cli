package deploy

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNativeEnvironmentPreservesWebhookConfiguration(t *testing.T) {
	_, record := nativeFixture(t)
	record.Endpoint = "http://127.0.0.1:15300"
	record.Port = 15300
	readEnvironment := func() map[string]string {
		env := map[string]string{}
		for _, entry := range NativeEnvironment(record) {
			name, value, _ := strings.Cut(entry, "=")
			env[name] = value
		}
		return env
	}
	if got := readEnvironment()["API__WEBHOOK_PREFIX"]; got != record.Endpoint {
		t.Fatalf("initial webhook = %q", got)
	}
	if err := os.WriteFile(filepath.Join(record.DataDir, "config.yaml"), []byte("api:\n  webhook_prefix: https://bot.example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, exists := readEnvironment()["API__WEBHOOK_PREFIX"]; exists {
		t.Fatal("restart overrides user webhook")
	}
	if got := readEnvironment()["API__PORT"]; got != "15300" {
		t.Fatalf("managed API port = %q", got)
	}
}

func TestNativePortsRejectRuntimeConflicts(t *testing.T) {
	for _, port := range []int{5401, 5410} {
		t.Run(fmt.Sprint(port), func(t *testing.T) {
			listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			err = CheckNativePorts(Record{Port: 0})
			if err == nil || !strings.Contains(err.Error(), fmt.Sprint(port)) || !strings.Contains(err.Error(), "Docker") {
				t.Fatalf("missing conflict diagnostic: %v", err)
			}
		})
	}
	for _, port := range []int{5401, 5410} {
		if err := CheckNativePorts(Record{Port: port}); err == nil {
			t.Fatalf("HTTP overlaps runtime port %d", port)
		}
	}
	if err := CheckNativePorts(Record{Port: 0}); err != nil {
		t.Fatalf("ports not released: %v", err)
	}
}

func TestProbeNativePortRejectsListeningSockets(t *testing.T) {
	for _, address := range []string{":0", "0.0.0.0:0", "127.0.0.1:0", "[::1]:0"} {
		t.Run(address, func(t *testing.T) {
			network := "tcp"
			if address == "0.0.0.0:0" {
				network = "tcp4"
			}
			listener, err := net.Listen(network, address)
			if err != nil {
				if address == "[::1]:0" {
					t.Skipf("IPv6 unavailable: %v", err)
				}
				t.Fatal(err)
			}
			defer listener.Close()
			port := listener.Addr().(*net.TCPAddr).Port
			if err := probeNativePort(port); err == nil || !strings.Contains(err.Error(), "already accepting connections") {
				t.Fatalf("listener %s was not detected by TCP dial: %v", listener.Addr(), err)
			}
		})
	}
}

func TestNativeExecutablePreservesStableSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink requires Windows privileges")
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	link := filepath.Join(dir, "lbctl")
	if err := os.Symlink(binary, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	got, err := nativeExecutable()
	if err != nil || got != link {
		t.Fatalf("stable executable = %q, %v", got, err)
	}
}

func nativeFixture(t *testing.T) (string, Record) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "instance")
	record := Record{Driver: DriverNative, DeploymentID: "native-test", Name: "test", CoreVersion: "v4.11.7", Port: 5300, DataDir: filepath.Join(dir, "data"), ServiceManager: "process"}
	if err := (Store{Dir: dir}).Write(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(record.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir, record
}

func TestNativeUpgradeRestoresVersionAndData(t *testing.T) {
	for _, failure := range []string{"", "prepare", "health", "canceled"} {
		t.Run(failure, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dir, record := nativeFixture(t)
			record.Autostart = new(false)
			if err := (Store{Dir: dir}).Write(context.Background(), record); err != nil {
				t.Fatal(err)
			}
			dataPath := filepath.Join(record.DataDir, "state.txt")
			if err := os.WriteFile(filepath.Join(record.DataDir, "config.yaml"), []byte("api: {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dataPath, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			calls := []string{}
			operations := nativeUpgradeOperations{
				prepare: func(context.Context, string, *Record, io.Writer) error {
					calls = append(calls, "prepare")
					if failure == "prepare" {
						return fmt.Errorf("download failed")
					}
					return nil
				},
				stop: func(ctx context.Context, _ string, record Record) error {
					calls = append(calls, "stop:"+record.CoreVersion)
					return ctx.Err()
				},
				start: func(_ context.Context, _ string, record Record) error {
					if record.Autostart == nil || *record.Autostart {
						t.Fatal("upgrade re-enabled autostart")
					}
					calls = append(calls, "start:"+record.CoreVersion)
					if record.CoreVersion == "v4.11.8" {
						return os.WriteFile(dataPath, []byte("migrated"), 0o600)
					}
					return nil
				},
				health: func(ctx context.Context, record Record, _ *http.Client) error {
					if failure == "canceled" && record.CoreVersion == "v4.11.8" {
						cancel()
						return ctx.Err()
					}
					if failure == "health" && record.CoreVersion == "v4.11.8" {
						return fmt.Errorf("healthz 503")
					}
					return nil
				},
			}
			backup, err := upgradeNative(ctx, dir, record, "v4.11.8", io.Discard, nil, operations)
			current, readErr := (Store{Dir: dir}).Read()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if current.Autostart == nil || *current.Autostart {
				t.Fatal("autostart preference was not preserved")
			}
			data, readErr := os.ReadFile(dataPath)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if failure == "" {
				if err != nil || backup == "" || current.CoreVersion != "v4.11.8" || string(data) != "migrated" {
					t.Fatalf("upgrade: %s %+v %v", data, current, err)
				}
			} else if err == nil || current.CoreVersion != "v4.11.7" || string(data) != "original" {
				t.Fatalf("rollback: %s %+v %v", data, current, err)
			}
			if failure == "prepare" && !reflect.DeepEqual(calls, []string{"prepare"}) {
				t.Fatalf("stopped before preparing: %v", calls)
			}
			if failure == "health" && !strings.Contains(err.Error(), "previous version and data restored") {
				t.Fatal(err)
			}
			if failure == "canceled" && !errors.Is(err, context.Canceled) {
				t.Fatalf("upgrade error = %v, want context cancellation", err)
			}
		})
	}
}

func TestNativeBackupExcludesRebuildableDataAndRetainsThree(t *testing.T) {
	dir, record := nativeFixture(t)
	for _, name := range []string{"config.yaml", "cache/file", "plugins/example/.venv/file", "plugins/example/state"} {
		path := filepath.Join(record.DataDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var backup string
	for count := 0; count < 4; count++ {
		var err error
		backup, err = BackupNative(context.Background(), dir, record)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneNativeBackups(dir); err != nil {
		t.Fatal(err)
	}
	backups, _ := filepath.Glob(filepath.Join(dir, "backups", "native-*"))
	if len(backups) != 3 {
		t.Fatal(backups)
	}
	for _, name := range []string{"config.yaml", "plugins/example/state"} {
		if _, err := os.Stat(filepath.Join(backup, "data", name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"cache", "plugins/example/.venv"} {
		if _, err := os.Stat(filepath.Join(backup, "data", name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected backup: %s", name)
		}
	}
}

func TestNativeBackupAndRestoreKeepSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs extra privileges on Windows")
	}
	dir, record := nativeFixture(t)
	home := filepath.Join(record.DataDir, "plugin-runtime", "artifacts", "sha256", "abc", "code", ".langbot-codex-home", "run")
	shared := filepath.Join(record.DataDir, "plugin-runtime", "artifacts", "sha256", "abc", "code", ".langbot-codex-home", "shared")
	for _, path := range []string{home, filepath.Join(shared, "sessions")} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(shared, "sessions", "s.jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../shared/sessions", filepath.Join(home, "sessions")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nonexistent/target", filepath.Join(home, "dangling")); err != nil {
		t.Fatal(err)
	}
	backup, err := BackupNative(context.Background(), dir, record)
	if err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "data")
	if err := nativeCopyData(context.Background(), filepath.Join(backup, "data"), restored); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{filepath.Join(backup, "data"), restored} {
		rel, _ := filepath.Rel(record.DataDir, home)
		for name, want := range map[string]string{"sessions": "../shared/sessions", "dangling": "/nonexistent/target"} {
			link, err := os.Readlink(filepath.Join(root, rel, name))
			if err != nil || link != want {
				t.Fatalf("%s/%s = %q, %v; want link %q", root, name, link, err, want)
			}
		}
		if data, err := os.ReadFile(filepath.Join(root, rel, "sessions", "s.jsonl")); err != nil || string(data) != "x" {
			t.Fatalf("shared file through link = %q, %v", data, err)
		}
	}
}

func TestNativeEnvironmentAndPinnedUVPlatforms(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64", "windows/amd64", "windows/arm64"} {
		if asset := UVAssets[platform]; asset.Name == "" || len(asset.SHA256) != 64 {
			t.Fatal(platform)
		}
	}
	t.Setenv("DOCKER_ENV", "true")
	env := strings.Join(NativeEnvironment(Record{ToolsDir: "/managed/tools", DataDir: "/managed/data", Port: 5310, PyPIIndex: "https://example.test/simple"}), "\n")
	for _, value := range []string{"API__PORT=5310", "LANGBOT_DATA_ROOT=/managed/data", "UV_PYTHON_PREFERENCE=only-managed", "LANGBOT_PLUGIN_PYPI_INDEX_URL=https://example.test/simple", "DOCKER_ENV=false", "UV_HTTP_TIMEOUT=120"} {
		if !strings.Contains(env, value) {
			t.Fatalf("missing %s", value)
		}
	}
}

func TestExtractUVOnlySelectsExecutable(t *testing.T) {
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(gzipWriter)
	for _, name := range []string{"uv-platform/uvx", "uv-platform/uv"} {
		content := []byte(name)
		if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	archive.Close()
	gzipWriter.Close()
	binary, err := extractUV(buffer.Bytes(), "uv.tar.gz", "uv")
	if err != nil || string(binary) != "uv-platform/uv" {
		t.Fatalf("%s %v", binary, err)
	}
}

func TestNativeLogRotationAndFollowCancellation(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "logs", "langbot.log")
	log := &rotatingLog{path: path}
	chunk := bytes.Repeat([]byte("x"), 6<<20)
	for count := 0; count < 6; count++ {
		if _, err := log.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	log.file.Close()
	files, _ := filepath.Glob(path + "*")
	if len(files) != 4 {
		t.Fatalf("unbounded logs: %v", files)
	}
	if err := os.WriteFile(path, []byte("first\nsecond\nthird\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := NativeLogs(context.Background(), dir, &output, 2, false); err != nil || output.String() != "second\nthird\n" {
		t.Fatalf("%s %v", output.String(), err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := NativeLogs(ctx, dir, io.Discard, 2, true); err != context.DeadlineExceeded {
		t.Fatal(err)
	}
}

func TestNativeLogTailBoundaries(t *testing.T) {
	long := strings.Repeat("x", 70<<10)
	blockLine := strings.Repeat("y", (32<<10)-1) + "\n"
	for _, tc := range []struct {
		name, content, want string
		tail                int
	}{
		{"empty", "", "", 3},
		{"empty last lines", "a\n\n\n", "\n\n", 2},
		{"only newline", "\n", "\n", 1},
		{"CRLF", "a\r\nb\r\n", "b\r\n", 1},
		{"unterminated", "a\nb", "b\n", 1},
		{"preserve long line", "before\n" + long + "\nafter\n", long + "\nafter\n", 2},
		{"skip long line", long + "\nafter", "after\n", 1},
		{"newline before block", "skip\n" + blockLine, blockLine, 1},
		{"newline at block boundary", "skip\n" + blockLine[1:], blockLine[1:], 1},
		{"last line spans blocks", "skip\n" + long, long + "\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "logs"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "logs", "langbot.log"), []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := NativeLogs(t.Context(), dir, &out, tc.tail, false); err != nil || out.String() != tc.want {
				t.Fatalf("tail = %d bytes, want %d, error %v", out.Len(), len(tc.want), err)
			}
		})
	}
}

func TestNativeLogFollowPartialLines(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "logs", "langbot.log")
	if err := os.WriteFile(path+".1", []byte("omitted\nol"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("der\nfirst"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, writer := io.Pipe()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		writer.CloseWithError(NativeLogs(ctx, dir, writer, 2, true))
	}()
	t.Cleanup(func() {
		cancel()
		reader.Close()
		<-done
	})
	expect := func(want string) {
		t.Helper()
		got := make([]byte, len(want))
		if _, err := io.ReadFull(reader, got); err != nil || string(got) != want {
			t.Fatalf("got %q, want %q: %v", got, want, err)
		}
	}
	expect("older\nfirst")
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString(" continued\nunfinished")
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	expect(" continued\nunfinished")
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	expect("\n")
	if err := os.WriteFile(path, []byte("new log\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	expect("new log\n")
}

func TestNativeLogRetainedTail(t *testing.T) {
	for _, tc := range []struct {
		name string
		// Index 0 is the active file; older archives use their suffix.
		files map[int]string
		tail  int
		want  string
	}{
		{"all archives", map[int]string{0: "new\n", 1: "one\n", 2: "two\n", 3: "old\nthree\n", 4: "expired\n"}, 4, "three\ntwo\none\nnew\n"},
		{"split record", map[int]string{0: "ken\r\nend\n", 1: "skip\nAPI to", 2: "older\n"}, 2, "API token\r\nend\n"},
		{"split CRLF", map[int]string{0: "\n", 1: "line\r"}, 1, "line\r\n"},
		{"blank and partial", map[int]string{0: "end", 1: "old\n\n"}, 2, "\nend\n"},
		{"missing active", map[int]string{1: "retained"}, 3, "retained\n"},
		{"empty active", map[int]string{0: "", 1: "older\n"}, 1, "older\n"},
		{"gap between fragments", map[int]string{0: "new\n", 2: "old"}, 2, "old\nnew\n"},
		{"tail ends at gap", map[int]string{0: "new\n", 2: "old"}, 1, "new\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "logs"), 0o700); err != nil {
				t.Fatal(err)
			}
			for i, data := range tc.files {
				path := filepath.Join(dir, "logs", "langbot.log")
				if i > 0 {
					path += fmt.Sprintf(".%d", i)
				}
				if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var out bytes.Buffer
			if err := NativeLogs(t.Context(), dir, &out, tc.tail, false); err != nil || out.String() != tc.want {
				t.Fatalf("got %q, want %q, error %v", &out, tc.want, err)
			}
		})
	}
}

func TestNativeLogFollowRetainedRotations(t *testing.T) {
	for _, tc := range []struct {
		name, unread, want string
		successors         []string
	}{
		{"empty replacement", " finished\npart", " finished\npart", []string{""}},
		{"new data", "tail\n", "tail\nnew\n", []string{"new\n"}},
		{"multiple rotations within one line", "cret", "cret crosses files\n", []string{" crosses ", "", "files\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "logs"), 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "logs", "langbot.log")
			if err := os.WriteFile(path, []byte("se"), 0o600); err != nil {
				t.Fatal(err)
			}
			reader, writer := io.Pipe()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			done := make(chan struct{})
			go func() {
				defer close(done)
				writer.CloseWithError(NativeLogs(ctx, dir, writer, 1, true))
			}()
			t.Cleanup(func() { cancel(); reader.Close(); <-done })
			expect := func(want string) {
				t.Helper()
				b := make([]byte, len(want))
				if _, err := io.ReadFull(reader, b); err != nil || string(b) != want {
					t.Fatalf("got %q, want %q, err %v", b, want, err)
				}
			}
			// Block the initial snapshot in the pipe while the writer appends
			// unseen bytes and rotates up to three times before the next poll.
			expect("s")
			appendToLog := func(s string) {
				t.Helper()
				f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, err = f.WriteString(s)
				f.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			appendToLog(tc.unread)
			for i, data := range tc.successors {
				for j := i; j > 0; j-- {
					if err := os.Rename(fmt.Sprintf("%s.%d", path, j), fmt.Sprintf("%s.%d", path, j+1)); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Rename(path, path+".1"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			expect("e" + tc.want)
			appendToLog(" remainder\n")
			expect(" remainder\n")
		})
	}
}

func TestNativeLogArchivesSkipAliases(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "logs", "langbot.log")
	if err := os.WriteFile(path, []byte("current\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// During rotation an already opened file can appear at the next name.
	if err := os.Link(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".2", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".3", []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := NativeLogs(t.Context(), dir, &out, 4, false); err != nil || out.String() != "old\ncurrent\n" {
		t.Fatalf("aliases: %q, %v", &out, err)
	}
	t.Run("symlink", func(t *testing.T) {
		external := filepath.Join(t.TempDir(), "external")
		if err := os.WriteFile(external, []byte("private\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path + ".1"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(external, path+".1"); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlink unavailable: %v", err)
			}
			t.Fatal(err)
		}
		out.Reset()
		if err := NativeLogs(t.Context(), dir, &out, 4, false); err != nil || out.String() != "old\ncurrent\n" {
			t.Fatalf("symlink: %q, %v", &out, err)
		}
	})
}

func TestNativeHealthUsesHealthz(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/healthz" {
			t.Errorf("wrong path %s", request.URL.Path)
		}
		writer.WriteHeader(200)
	}))
	defer server.Close()
	if err := NativeHealth(context.Background(), Record{Endpoint: server.URL}, server.Client()); err != nil {
		t.Fatal(err)
	}
}

func TestNativeHealthFailsWhenProcessExited(t *testing.T) {
	dir, record := nativeFixture(t)
	record.Endpoint = "http://127.0.0.1:1"
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := WaitNativeHealth(ctx, record, nil)
	if err == nil || !strings.Contains(err.Error(), "process exited") {
		t.Fatalf("%s: %v", dir, err)
	}
}

func TestNativeHealthExplainsInterruptedPackageInstall(t *testing.T) {
	dir, record := nativeFixture(t)
	record.Endpoint = "http://127.0.0.1:1"
	logs := filepath.Join(filepath.Dir(record.DataDir), "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logs, "langbot.log"), []byte("C:\\venv\\Scripts\\python.exe: No module named langbot\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := WaitNativeHealth(ctx, record, nil)
	if err == nil || !strings.Contains(err.Error(), "rerun the same lbctl install") {
		t.Fatalf("%s: %v", dir, err)
	}
}

func TestDockerMirrorSettingsSurviveUpgrade(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "instance")
	assets, err := NewInstallAssets(dir, "v4.11.7", "basic", 5300, InstallNetworkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	repository, index := "docker.langbot.app/rockchin/langbot", "https://mirrors.aliyun.com/pypi/simple"
	if err := assets.SetImageRepository(repository); err != nil {
		t.Fatal(err)
	}
	assets.SetPackageIndex(index)
	record := assets.Record("mirror-test", "")
	record.ImageRepository, record.PyPIIndex = repository, index
	if err := (Store{Dir: dir}).Write(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	if err := assets.Write(); err != nil {
		t.Fatal(err)
	}
	if err := ValidateOwnedLayout(record, dir); err != nil {
		t.Fatal(err)
	}
	content, _, err := ComposeForUpgrade(record, dir, "v4.11.8")
	if err != nil || !strings.Contains(string(content), repository+":v4.11.8") || strings.Count(string(content), index) != 2 {
		t.Fatalf("%s %v", content, err)
	}
}

func TestNativeEnvironmentKeepsUserUVHTTPTimeout(t *testing.T) {
	t.Setenv("UV_HTTP_TIMEOUT", "600")
	env := strings.Join(NativeEnvironment(Record{ToolsDir: "/managed/tools", DataDir: "/managed/data"}), "\n")
	if !strings.Contains(env, "UV_HTTP_TIMEOUT=600") || strings.Contains(env, "UV_HTTP_TIMEOUT=120") {
		t.Fatal("user UV_HTTP_TIMEOUT must win over the managed default")
	}
}
