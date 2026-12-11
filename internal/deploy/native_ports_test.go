package deploy

import (
	"fmt"
	"net"
	"strings"
	"testing"
)

func listenLoopback(t *testing.T, port int) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Skipf("port %d unavailable on this host: %v", port, err)
	}
	return listener
}

func freeNativePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

// A second native instance (LangBot Desktop next to a `default` instance)
// moves its Plugin Runtime debug port and must not trip over 5401/5410.
func TestNativePortsAllowSecondInstanceWithCustomDebugPort(t *testing.T) {
	debug := listenLoopback(t, 5401)
	defer debug.Close()
	box := listenLoopback(t, 5410)
	defer box.Close()

	record := Record{Port: freeNativePort(t), NativeDebugPort: freeNativePort(t)}
	if err := CheckNativePorts(record); err != nil {
		t.Fatalf("second instance rejected: %v", err)
	}
	if warning := NativeBoxRelayWarning(record); !strings.Contains(warning, "5410") {
		t.Fatalf("missing Box relay warning: %q", warning)
	}

	// The default single-instance layout keeps the strict, explicit error.
	if err := CheckNativePorts(Record{Port: record.Port}); err == nil || !strings.Contains(err.Error(), "5401") {
		t.Fatalf("default instance accepted busy 5401: %v", err)
	}
	if warning := NativeBoxRelayWarning(Record{Port: record.Port}); warning != "" {
		t.Fatalf("default instance got a relay warning: %q", warning)
	}
}

func TestNativePortsRejectBusyCustomDebugPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	err = CheckNativePorts(Record{Port: freeNativePort(t), NativeDebugPort: port})
	if err == nil || !strings.Contains(err.Error(), fmt.Sprint(port)) || !strings.Contains(err.Error(), "--plugin-debug-port") {
		t.Fatalf("busy custom debug port: %v", err)
	}
	if err := CheckNativePorts(Record{Port: port, NativeDebugPort: port}); err == nil {
		t.Fatal("HTTP and debug port overlap accepted")
	}
}

func TestNativeEnvironmentPassesCustomDebugPort(t *testing.T) {
	env := strings.Join(NativeEnvironment(Record{ToolsDir: "/managed/tools", DataDir: "/managed/data", Port: 5301, NativeDebugPort: 5402}), "\n")
	if !strings.Contains(env, "PLUGIN__DISPLAY_PLUGIN_DEBUG_URL=ws://localhost:5402/plugin/debug/ws") {
		t.Fatalf("debug URL missing: %s", env)
	}
	env = strings.Join(NativeEnvironment(Record{ToolsDir: "/managed/tools", DataDir: "/managed/data", Port: 5300}), "\n")
	if strings.Contains(env, "PLUGIN__DISPLAY_PLUGIN_DEBUG_URL") {
		t.Fatal("default instance must keep its configured debug URL")
	}
}

func TestValidateNativeDebugPortNeedsSupportingCore(t *testing.T) {
	if err := ValidateNativeDebugPort(Record{CoreVersion: "v4.11.4", NativeDebugPort: 5402}); err == nil {
		t.Fatal("Core 4.11.4 cannot move the debug port")
	}
	for _, record := range []Record{{CoreVersion: "v4.11.5", NativeDebugPort: 5402}, {CoreVersion: "v4.12.1", NativeDebugPort: 5402}, {CoreVersion: "v4.11.0"}} {
		if err := ValidateNativeDebugPort(record); err != nil {
			t.Fatalf("%+v: %v", record, err)
		}
	}
}
