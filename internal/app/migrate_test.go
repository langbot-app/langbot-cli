package app

import (
	"github.com/langbot-app/langbot-cli/internal/deploy"
	"github.com/langbot-app/langbot-cli/internal/result"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestMigrationRestoresTargetOnPortConflict(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	targetPort := listener.Addr().(*net.TCPAddr).Port
	source, target := migrationFixture(t, targetPort)
	service := Service{}
	if _, err = service.Migrate(t.Context(), source, target, true, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(target, "backups")); !os.IsNotExist(err) {
		t.Fatal("dry run created a backup", err)
	}
	response, err := service.Migrate(t.Context(), source, target, false, "", false)
	if err == nil {
		t.Fatal("migration unexpectedly started on a bound port")
	}
	if response.Data == nil || response.Data.(map[string]any)["backup_dir"] == "" {
		t.Fatal("did not reach startup", err)
	}
	data := response.Data.(map[string]any)
	if data["failed_step"] != "migrate_start" || data["rolled_back"] != true || !strings.Contains(result.AsError(err).Message, strconv.Itoa(targetPort)) {
		t.Fatalf("unexpected rollback report: %+v: %v", data, err)
	}
	for _, dir := range []string{source, target} {
		marker, err := os.ReadFile(filepath.Join(dir, "data", "marker"))
		if err != nil || string(marker) != dir {
			t.Fatal("incorrect data after rollback", dir, err)
		}
	}
}

func migrationFixture(t *testing.T, targetPort int) (string, string) {
	t.Helper()
	source := t.TempDir()
	target := t.TempDir()
	for dir, port := range map[string]int{source: 5300, target: targetPort} {
		record := deploy.Record{Name: filepath.Base(dir), DeploymentID: filepath.Base(dir), CoreVersion: "v4.12.1", Driver: deploy.DriverNative, DataDir: filepath.Join(dir, "data"), ServiceManager: "process", Port: port}
		if err := (deploy.Store{Dir: dir}).Write(t.Context(), record); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(record.DataDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(record.DataDir, "config.yaml"), []byte("database: {use: sqlite}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(record.DataDir, "marker"), []byte(dir), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return source, target
}

type stalledMigrationStep string

func (step stalledMigrationStep) Write(p []byte) (int, error) {
	if strings.HasPrefix(string(p), string(step)+" ") {
		time.Sleep(2 * time.Hour)
	}
	return len(p), nil
}

func TestMigrationTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source, target := migrationFixture(t, 5301)
		service := Service{deps: Dependencies{LocalLogErr: stalledMigrationStep("migrate_preflight")}}
		if _, err := service.Migrate(t.Context(), source, target, true, "", false); err != nil {
			t.Fatalf("default preflight: %v", err)
		}

		response, err := service.Migrate(t.Context(), source, target, true, "1h", true)
		data := response.Data.(map[string]any)
		if err == nil || result.AsError(err).Kind != "interrupted" || data["failed_step"] != "migrate_preflight" || data["rolled_back"] != false {
			t.Fatalf("preflight timeout: %+v, %v", data, err)
		}

		service.deps.LocalLogErr = stalledMigrationStep("migrate_copy")
		response, err = service.Migrate(t.Context(), source, target, false, "1h", true)
		data = response.Data.(map[string]any)
		if err == nil || result.AsError(err).Kind != "interrupted" || data["failed_step"] != "migrate_copy" || data["rolled_back"] != true {
			t.Fatalf("timeout after backup: %+v, %v", data, err)
		}
		marker, err := os.ReadFile(filepath.Join(target, "data", "marker"))
		if err != nil || string(marker) != target {
			t.Fatalf("restored marker = %q, %v", marker, err)
		}
	})
}
