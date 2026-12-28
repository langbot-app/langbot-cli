package deploy

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLaunchdStart drives the real launchd. LBCTL_LAUNCHD_BINARY is a built lbctl.
func TestLaunchdStart(t *testing.T) {
	binary := os.Getenv("LBCTL_LAUNCHD_BINARY")
	if binary == "" {
		t.Skip("LBCTL_LAUNCHD_BINARY is not set")
	}
	launchctl := func(args ...string) {
		t.Helper()
		if output, err := exec.Command("launchctl", args...).CombinedOutput(); err != nil {
			t.Fatalf("launchctl %v: %v: %s", args, err, output)
		}
	}
	waitStopped := func(t *testing.T, dir string) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); NativeRunning(dir); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("supervisor is still running")
			}
		}
	}
	for name, prepare := range map[string]func(*testing.T, string, string){
		"fresh": func(*testing.T, string, string) {},
		// The supervisor exits 0 on native.stop, so launchd keeps the idle job loaded.
		"loaded but exited": func(t *testing.T, dir, target string) {
			record, _ := (Store{Dir: dir}).Read()
			if err := NativeStart(t.Context(), dir, record); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "native.stop"), []byte("stop"), 0o600); err != nil {
				t.Fatal(err)
			}
			waitStopped(t, dir)
		},
		"disabled": func(_ *testing.T, _, target string) { launchctl("disable", target) },
		// bootstrap fails with "5: Input/output error", as it does when macOS blocks the login item.
		"refused": func(t *testing.T, _, target string) {
			home, err := os.UserHomeDir()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(home, "Library", "LaunchAgents", filepath.Base(target)+".plist")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := listener.Addr().(*net.TCPAddr).Port
			listener.Close()
			record := Record{
				DeploymentID: "test-" + filepath.Base(filepath.Dir(dir)) + strings.ReplaceAll(name, " ", "-"),
				Driver:       DriverNative, CoreVersion: "v9.9.9", ServiceManager: "launchd", Port: port,
			}
			if err := (Store{Dir: dir}).Write(t.Context(), record); err != nil {
				t.Fatal(err)
			}
			python := NativePython(dir, record.CoreVersion)
			if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(python, []byte("#!/bin/sh\nexec sleep 600\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := InstallNativeService(t.Context(), dir, record); err != nil {
				t.Fatal(err)
			}
			path, err := nativeServicePath(record)
			if err != nil {
				t.Fatal(err)
			}
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			plist, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(strings.Replace(string(plist), self, binary, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			target := "gui/" + currentUID(t) + "/" + nativeServiceName(record)
			t.Cleanup(func() {
				_ = exec.Command("launchctl", "bootout", target).Run()
				_ = exec.Command("launchctl", "enable", target).Run()
				_ = os.Remove(path)
			})
			prepare(t, dir, target)

			started := time.Now()
			if err := NativeStart(t.Context(), dir, record); err != nil {
				state, _ := exec.Command("launchctl", "print", target).CombinedOutput()
				t.Fatalf("start failed after %s: %v\n%s", time.Since(started), err, state)
			}
			t.Logf("started in %s", time.Since(started))
			if err := NativeStop(context.Background(), dir, record); err != nil {
				t.Fatal(err)
			}
			if NativeRunning(dir) {
				t.Fatal("still running after stop")
			}
			if err := exec.Command("launchctl", "print", target).Run(); err == nil {
				t.Fatal("job is still loaded after stop")
			}
		})
	}
}

func currentUID(t *testing.T) string {
	t.Helper()
	output, err := exec.Command("id", "-u").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}
