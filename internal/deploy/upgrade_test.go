package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func TestUpgradePreflightExplainsBackupPermissions(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires unprivileged Unix permission checks")
	}
	for _, target := range []string{"backup_root", "data_directory", "data_file"} {
		t.Run(target, func(t *testing.T) {
			record, dir := upgradeFixture(t)
			path := filepath.Join(dir, "backups")
			mode := os.FileMode(0o500)
			if target == "backup_root" {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			} else if target == "data_directory" {
				path = filepath.Join(record.DataDir, "plugins")
				mode = 0
			} else {
				path = filepath.Join(record.DataDir, "langbot.db")
				mode = 0
			}
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(path, 0o700) })
			_, _, err := InspectUpgradeData(record)
			if err == nil || !strings.Contains(err.Error(), "sudo") || !strings.Contains(err.Error(), "chown") {
				t.Fatalf("missing actionable permission error: %v", err)
			}
		})
	}
}

func upgradeFixture(t *testing.T) (Record, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "deployment")
	assets, err := NewInstallAssets(dir, "v4.10.9", "basic", 15300, InstallNetworkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	record := assets.Record("local-test", "sha256:source")
	if err := (Store{Dir: dir}).Write(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	if err := assets.Write(); err != nil {
		t.Fatal(err)
	}
	config := "database:\n  use: sqlite\n  sqlite:\n    path: data/langbot.db\nvdb:\n  use: chroma\nstorage:\n  use: local\n"
	for name, value := range map[string]string{"config.yaml": config, "langbot.db": "original database", "plugins/example/file.txt": "plugin state"} {
		path := filepath.Join(record.DataDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return record, dir
}

func TestUpgradeOnlyAcceptsNewerStableVersionAndOwnedAssets(t *testing.T) {
	for _, test := range []struct {
		current, target string
		want            int
	}{
		{"v4.10.9", "v4.10.10", -1}, {"v4.10.10", "v4.10.10", 0},
		{"v5.0.0", "v4.99.99", 1},
	} {
		got, err := CompareReleaseVersions(test.current, test.target)
		if err != nil || got != test.want {
			t.Fatalf("compare %s %s = %d, %v", test.current, test.target, got, err)
		}
	}
	if _, err := CompareReleaseVersions("latest", "v4.10.10"); err == nil {
		t.Fatal("latest 必须拒绝")
	}
	record, dir := upgradeFixture(t)
	updated, digest, err := ComposeForUpgrade(record, dir, "v4.10.10")
	if err != nil || !strings.Contains(string(updated), "rockchin/langbot:v4.10.10") || !strings.HasPrefix(digest, "sha256:") {
		t.Fatalf("ComposeForUpgrade() = %s, %s, %v", updated, digest, err)
	}
	if err := os.WriteFile(record.ComposeFile, []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ComposeForUpgrade(record, dir, "v4.10.10"); err == nil {
		t.Fatal("手改 Compose 后不得自动升级")
	}
}

func TestUpgradeBackupVerifiesDataAndPreservesEnv(t *testing.T) {
	record, dir := upgradeFixture(t)
	bytes, free, err := InspectUpgradeData(record)
	if err != nil || bytes == 0 || free == 0 {
		t.Fatalf("InspectUpgradeData() = %d, %d, %v", bytes, free, err)
	}
	state := UpgradeState{DeploymentID: record.DeploymentID, SourceVersion: record.CoreVersion, TargetVersion: "v4.10.10", SourceCompose: fileDigestPath(record.ComposeFile), Phase: "stopped"}
	backup, err := CreateUpgradeBackup(context.Background(), record, state, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyUpgradeBackup(backup); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"data/config.yaml", "data/langbot.db", "data/plugins/example/file.txt", "compose.yaml", ".env", "manifest.yaml"} {
		if !regularFile(filepath.Join(backup, name)) {
			t.Fatalf("备份缺少 %s", name)
		}
	}
	if err := os.WriteFile(filepath.Join(backup, "data", "langbot.db"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyUpgradeBackup(backup); err == nil {
		t.Fatal("备份内容修改后必须检测到摘要不一致")
	}
	if _, err := os.Stat(filepath.Join(dir, "upgrade-state.yaml")); !os.IsNotExist(err) {
		t.Fatal("备份不应自行写入升级状态")
	}
}

func TestUpgradeRejectsExternalPersistenceAndInterruptedState(t *testing.T) {
	record, dir := upgradeFixture(t)
	configPath := filepath.Join(record.DataDir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("database:\n  use: postgresql\nvdb:\n  use: chroma\nstorage:\n  use: local\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := InspectUpgradeData(record); err == nil {
		t.Fatal("外部 PostgreSQL 不得自动升级")
	}
	state := UpgradeState{DeploymentID: record.DeploymentID, SourceVersion: "v4.10.9", TargetVersion: "v4.10.10", Phase: "compose_switched"}
	if err := WriteUpgradeState(dir, state); err != nil {
		t.Fatal(err)
	}
	if err := CheckUpgradeInterrupted(dir); err == nil {
		t.Fatal("未完成升级不得再次执行生命周期修改")
	}
	status, err := (Diagnostics{Dir: dir, Store: Store{Dir: dir}, Runner: &fakeRunner{docker: map[string]CommandResult{"info --format {{.ServerVersion}}": {Stdout: "29"}}}}).Status(context.Background())
	if status.Upgrade == nil || status.Upgrade.Phase != "compose_switched" {
		t.Fatalf("status 未恢复升级阶段: %+v, %v", status.Upgrade, err)
	}
	state.Phase = "completed"
	if err := WriteUpgradeState(dir, state); err != nil {
		t.Fatal(err)
	}
	if err := CheckUpgradeInterrupted(dir); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeBackupStopsOnCanceledContext(t *testing.T) {
	record, dir := upgradeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := CreateUpgradeBackup(ctx, record, UpgradeState{SourceVersion: "v4.10.9", SourceCompose: fileDigestPath(record.ComposeFile)}, dir)
	if err == nil {
		t.Fatal("取消后不得继续复制数据备份")
	}
}

func TestUpgradeBackupInventoryUsesRecordedMetadataAndCurrentReference(t *testing.T) {
	record, dir := upgradeFixture(t)
	state := UpgradeState{DeploymentID: record.DeploymentID, SourceVersion: record.CoreVersion, TargetVersion: "v4.10.10", SourceCompose: fileDigestPath(record.ComposeFile), Phase: "stopped"}
	first, err := CreateUpgradeBackup(context.Background(), record, state, dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := CreateUpgradeBackup(context.Background(), record, state, dir)
	if err != nil {
		t.Fatal(err)
	}
	state.BackupDir, state.Phase, state.FailureStep = second, "recovery_required", "compose_up"
	if err := WriteUpgradeState(dir, state); err != nil {
		t.Fatal(err)
	}
	// Payload edits and unlisted files are not read or represented as integrity checks.
	if err := os.WriteFile(filepath.Join(first, "data", "langbot.db"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(first, "extra.bin"), []byte("not part of manifest"), 0o600); err != nil {
		t.Fatal(err)
	}
	var manifest BackupManifest
	data, _ := os.ReadFile(filepath.Join(first, "manifest.yaml"))
	if err := yaml.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	wantBytes, _ := upgradeManifestBytes(manifest)
	before, _ := os.ReadFile(filepath.Join(dir, upgradeStateFile))
	got, err := ListUpgradeBackups(context.Background(), dir)
	if err != nil || got.Partial || len(got.Backups) != 2 {
		t.Fatalf("inventory=%+v err=%v", got, err)
	}
	for _, row := range got.Backups {
		if row.SourceVersion != record.CoreVersion || row.ManifestPayloadBytes == nil || *row.ManifestPayloadBytes != wantBytes || row.PayloadVerified || row.CreatedAt.Location() != time.UTC || !filepath.IsAbs(row.Path) {
			t.Fatalf("row=%+v", row)
		}
		if row.Path == second {
			if !row.CurrentStateReferenced || row.CurrentState == nil || row.CurrentState.TargetVersion != "v4.10.10" || row.CurrentState.FailureStep != "compose_up" {
				t.Fatalf("current reference=%+v", row)
			}
		} else if row.CurrentStateReferenced || row.CurrentState != nil {
			t.Fatalf("historical result inferred: %+v", row)
		}
	}
	after, _ := os.ReadFile(filepath.Join(dir, upgradeStateFile))
	if string(before) != string(after) {
		t.Fatal("inventory changed upgrade state")
	}
}

func TestUpgradeBackupInventoryIsolatesInvalidForeignAndLargeMetadata(t *testing.T) {
	_, dir := upgradeFixture(t)
	record, err := (Store{Dir: dir}).Read()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "backups")
	write := func(name string, snapshot Record, manifest []byte) string {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		data, _ := yaml.Marshal(snapshot)
		if err := os.WriteFile(filepath.Join(path, recordFileName), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if manifest != nil {
			if err := os.WriteFile(filepath.Join(path, "manifest.yaml"), manifest, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return path
	}
	valid, _ := yaml.Marshal(BackupManifest{SourceVersion: record.CoreVersion, ComposeDigest: fileDigest(nil), Files: []BackupFile{{Path: "data/value", Size: 17, SHA256: fileDigest(nil)}}})
	// Historical paths and Compose names can change without changing persistent identity.
	moved := record
	moved.DataDir, moved.ComposeProject = filepath.Join(t.TempDir(), "old-data"), "old-project"
	write("upgrade-20260101T000000.000000001", moved, valid)
	write("upgrade-20260101T000000.000000002", record, []byte("files: [broken"))
	write("upgrade-20260101T000000.000000003", record, []byte(strings.Repeat("#", upgradeMetadataLimit+1)))
	write("upgrade-20260101T000000.000000004", record, nil)
	foreign := record
	foreign.DeploymentID = "another-instance"
	write("upgrade-20260101T000000.000000005", foreign, nil)
	write(".upgrade-in-progress", record, valid)
	mixed := strings.Replace(string(valid), record.CoreVersion, "v4.99.99", 1)
	write("upgrade-20260101T000000.000000007", record, []byte(mixed))
	got, err := ListUpgradeBackups(context.Background(), dir)
	if err != nil || !got.Partial || len(got.Backups) != 5 || len(got.Issues) != 4 {
		t.Fatalf("inventory=%+v err=%v", got, err)
	}
	for _, row := range got.Backups {
		if strings.HasSuffix(row.Path, "000000001") {
			if row.ManifestPayloadBytes == nil || *row.ManifestPayloadBytes != 17 {
				t.Fatalf("valid sibling lost: %+v", row)
			}
		} else if row.ManifestPayloadBytes != nil || row.SourceVersion != "" || row.MetadataStatus != "incomplete" {
			t.Fatalf("bad metadata presented as known: %+v", row)
		}
	}
	link := filepath.Join(root, "upgrade-20260101T000000.000000006")
	if err := os.Symlink(t.TempDir(), link); err == nil {
		got, err := ListUpgradeBackups(context.Background(), dir)
		if err != nil || len(got.Backups) != 5 || len(got.Issues) != 5 {
			t.Fatalf("followed link: %+v %v", got, err)
		}
	}
}

func TestUpgradeBackupInventoryAllowsParentAliasButRejectsLinkedBackups(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "instance")
	if err := (Store{Dir: dir}).Write(t.Context(), Record{DeploymentID: "test", Driver: DriverNative}); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(filepath.Dir(dir), alias); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	root := filepath.Join(dir, "backups")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ListUpgradeBackups(t.Context(), filepath.Join(alias, "instance")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), root); err != nil {
		t.Fatal(err)
	}
	if _, err := ListUpgradeBackups(t.Context(), dir); !errors.Is(err, ErrNotManaged) {
		t.Fatalf("linked backup root: %v", err)
	}
}

func TestUpgradeBackupInventoryNativeAndMissingReference(t *testing.T) {
	record, dir := upgradeFixture(t)
	got, err := ListUpgradeBackups(context.Background(), dir)
	if err != nil || got.Partial || len(got.Backups) != 0 {
		t.Fatalf("empty=%+v err=%v", got, err)
	}
	state := UpgradeState{DeploymentID: record.DeploymentID, SourceVersion: record.CoreVersion, TargetVersion: "v4.10.10", Phase: "recovery_required", BackupDir: filepath.Join(dir, "backups", "upgrade-20260101T000000.000000001")}
	if err := WriteUpgradeState(dir, state); err != nil {
		t.Fatal(err)
	}
	got, err = ListUpgradeBackups(context.Background(), dir)
	if err != nil || !got.Partial || len(got.Issues) != 1 || got.Issues[0].Code != "referenced_backup_missing" {
		t.Fatalf("lost reference=%+v err=%v", got, err)
	}
	record.Driver = DriverNative
	if err := (Store{Dir: dir}).Write(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	for index, children := range [][]string{{"data"}, {"data", "failed-data"}, {"failed-data"}} {
		for _, child := range children {
			if err := os.MkdirAll(filepath.Join(dir, "backups", fmt.Sprintf("native-20260101T000000.%09d", index), child), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err = ListUpgradeBackups(context.Background(), dir)
	if err != nil || !got.Partial || len(got.Backups) != 3 {
		t.Fatalf("native=%+v err=%v", got, err)
	}
	for _, row := range got.Backups {
		if row.ManifestPayloadBytes != nil || row.SourceVersion != "" || row.CurrentState != nil || row.CurrentStateReferenced || row.DataPresent == nil || row.FailedDataPresent == nil {
			t.Fatalf("native inference=%+v", row)
		}
		if strings.HasSuffix(row.Path, "000000002") && (row.MetadataStatus != "incomplete" || *row.DataPresent || !*row.FailedDataPresent) {
			t.Fatalf("residual marked ready: %+v", row)
		}
	}
	if _, err := ListUpgradeBackups(context.Background(), t.TempDir()); !errors.Is(err, ErrNotManaged) {
		t.Fatalf("unmanaged=%v", err)
	}
}
