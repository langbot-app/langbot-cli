package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/langbot-app/langbot-cli/internal/deploy"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
	"github.com/langbot-app/langbot-cli/internal/telemetry"
)

func (service *Service) migrationDir(value string) (string, error) {
	if value == "" {
		return "", result.New("input", "--from and --to are required")
	}
	var dir string
	var err error
	if filepath.IsAbs(value) || strings.ContainsAny(value, `/\`) || value == "." {
		dir, err = service.namedLocalDir("", value)
	} else {
		dir, err = service.namedLocalDir(value, "")
	}
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(dir)
}

func (service *Service) Migrate(ctx context.Context, from, to string, dry bool) (Result, error) {
	sourceDir, err := service.migrationDir(from)
	if err != nil {
		return Result{}, err
	}
	targetDir, err := service.migrationDir(to)
	if err != nil {
		return Result{}, err
	}
	sourceInfo, err := os.Stat(sourceDir)
	if err != nil {
		return Result{}, err
	}
	targetInfo, err := os.Stat(targetDir)
	if err != nil {
		return Result{}, err
	}
	if os.SameFile(sourceInfo, targetInfo) {
		return Result{}, result.New("precondition", "source and target are the same instance")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	var response Result
	run := func() error {
		var runErr error
		response, runErr = service.migrateLocal(ctx, sourceDir, targetDir, dry)
		return runErr
	}
	if dry {
		err = run()
	} else {
		dirs := []string{sourceDir, targetDir}
		slices.Sort(dirs)
		err = deploy.WithMutationLock(ctx, dirs[0], func() error { return deploy.WithMutationLock(ctx, dirs[1], run) })
	}
	return response, err
}

func (service *Service) migrateLocal(ctx context.Context, sourceDir, targetDir string, dry bool) (response Result, failure error) {
	step := func(id, title string) {
		telemetry.SetStep(ctx, id)
		if service.deps.LocalLogErr != nil {
			fmt.Fprintln(service.deps.LocalLogErr, id, i18n.T(title))
		}
	}
	step("migrate_preflight", "Check migration prerequisites")
	sourceStore := deploy.Store{Dir: sourceDir}
	source, err := sourceStore.Read()
	if err != nil {
		return Result{}, err
	}
	target, err := (deploy.Store{Dir: targetDir}).Read()
	if err != nil {
		return Result{}, err
	}
	if source.Uninstalled || target.Uninstalled || target.Driver != deploy.DriverNative {
		return Result{}, result.New("precondition", "migration requires an installed source and a native target")
	}
	compose := source.Driver == deploy.DriverDockerCompose
	if !compose && source.Driver != deploy.DriverNative {
		return Result{}, result.New("precondition", "unsupported source driver")
	}
	nativeDataLayout := func(dir, data string) bool {
		parent, err := filepath.EvalSymlinks(filepath.Dir(data))
		info, statErr := os.Lstat(data)
		return err == nil && statErr == nil && info.IsDir() && filepath.Base(data) == "data" && parent == dir
	}
	if !nativeDataLayout(targetDir, target.DataDir) || (!compose && !nativeDataLayout(sourceDir, source.DataDir)) {
		return Result{}, result.New("precondition", "unexpected native data layout")
	}
	for _, pair := range [][2]string{{sourceDir, targetDir}, {targetDir, sourceDir}} {
		rel, err := filepath.Rel(pair[0], pair[1])
		if err == nil && filepath.IsLocal(rel) {
			return Result{}, result.New("precondition", "migration directories must not overlap")
		}
	}
	var layout deploy.MigrationMounts
	var size deploy.MigrationSize
	var skipped []string
	var raw []byte
	if compose {
		layout, err = deploy.ResolveMigrationMounts(ctx, service.localRunner(), source)
		if err == nil {
			size, skipped, raw, err = layout.Data(ctx, service.localRunner(), "")
		}
	} else {
		raw, err = os.ReadFile(filepath.Join(source.DataDir, "config.yaml"))
	}
	if err != nil {
		return Result{}, err
	}
	config, err := deploy.ParseSystemConfig(raw)
	if err != nil {
		return Result{}, err
	}
	warnings, err := deploy.MigrationVersionCheck(config, source, target, targetDir)
	if err != nil {
		return Result{}, err
	}
	warning, err := deploy.SetMigrationAddress(config, source, target)
	if err != nil {
		return Result{}, err
	}
	if warning != "" {
		warnings = append(warnings, warning)
	}
	if backend := config.Node("vdb.use"); backend != nil && backend.Value != "chroma" && (backend.Value != "seekdb" || config.Value("vdb.seekdb.mode", false) == "server") {
		warnings = append(warnings, i18n.T("Remote vector storage is shared; only its connection settings are copied."))
	}
	if config.Value("box.backend", false) == "docker" {
		if _, dockerErr := service.localRunner().Docker(ctx, "info", "--format", "{{.ServerVersion}}"); dockerErr != nil {
			if err = config.Set("box.backend", "host"); err != nil {
				return Result{}, err
			}
			warnings = append(warnings, i18n.T("Docker is unavailable; Box will use the native host backend."))
		}
	}
	for _, key := range []string{"plugin.runtime_ws_url", "box.runtime.endpoint"} {
		node := config.Node(key)
		if node != nil && (strings.Contains(node.Value, "langbot_plugin_runtime:") || strings.Contains(node.Value, "langbot_box:")) {
			if err = config.Unset(key); err != nil {
				return Result{}, err
			}
		}
	}
	configBytes, err := config.Bytes()
	if err != nil {
		return Result{}, err
	}
	if !compose {
		size, skipped, err = deploy.MigrationData(ctx, source.DataDir, "")
	}
	if err != nil {
		return Result{}, err
	}
	if err = deploy.CheckMigrationSpace(targetDir, size); err != nil {
		return Result{}, result.New("precondition", err.Error())
	}
	sourceRunning := deploy.NativeRunning(sourceDir)
	if compose {
		running, err := service.localRunner().Compose(ctx, source, "ps", "--quiet")
		if err != nil {
			return Result{}, err
		}
		sourceRunning = strings.TrimSpace(running.Stdout) != ""
	}
	startup, err := deploy.AutostartStatus(ctx, source)
	if err != nil {
		return Result{}, err
	}
	if compose && deploy.IsAdoptedLayout(source) {
		if err := deploy.CheckAdoptedMigrationPolicy(ctx, service.localRunner(), source); err != nil {
			return Result{}, result.New("precondition", err.Error())
		}
	}
	targetRunning := deploy.NativeRunning(targetDir)
	data := map[string]any{"source": map[string]any{"dir": sourceDir, "name": source.Name, "driver": source.Driver, "core_version": source.CoreVersion, "was_running": sourceRunning}, "target": map[string]any{"dir": targetDir, "name": target.Name, "core_version": target.CoreVersion}, "copied": size, "skipped": skipped, "warnings": warnings, "source_stopped": false, "source_autostart_disabled": false, "backup_dir": "", "rollback_command": "lbctl stop --dir " + nativeShellQuote(targetDir) + " && lbctl start --dir " + nativeShellQuote(sourceDir)}
	response = Result{Data: data}
	if dry {
		return response, nil
	}
	backup := filepath.Join(targetDir, "backups", "pre-migrate-"+time.Now().UTC().Format("20060102T150405.000000000Z"))
	var stoppedTarget, stoppedSource, backedUp, startedTarget, disabled bool
	defer func() {
		if failure == nil {
			return
		}
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer cancel()
		if startedTarget {
			if err := deploy.NativeStop(recovery, targetDir, target); err != nil {
				failure = errors.Join(failure, err)
				return
			}
		}
		if backedUp {
			if _, err := os.Stat(target.DataDir); err == nil {
				if err = os.Rename(target.DataDir, filepath.Join(backup, "failed-data")); err != nil {
					failure = errors.Join(failure, err)
					return
				}
			}
			if err := os.Rename(filepath.Join(backup, "data"), target.DataDir); err != nil {
				failure = errors.Join(failure, err)
				return
			}
		}
		if disabled {
			failure = errors.Join(failure, deploy.ChangeAutostart(recovery, sourceDir, source, true, service.localRunner()))
		}
		if stoppedSource {
			if compose {
				_, restartErr := service.localRunner().Compose(recovery, source, "start")
				failure = errors.Join(failure, restartErr)
			} else {
				failure = errors.Join(failure, deploy.NativeStart(recovery, sourceDir, source))
			}
		}
		if stoppedTarget {
			failure = errors.Join(failure, deploy.NativeStart(recovery, targetDir, target))
		}
	}()
	step("migrate_stop", "Stop target and source")
	if targetRunning {
		if err = deploy.NativeStop(ctx, targetDir, target); err != nil {
			return response, err
		}
		stoppedTarget = true
	}
	if sourceRunning {
		if compose {
			_, err = service.localRunner().Compose(ctx, source, "stop")
		} else {
			err = deploy.NativeStop(ctx, sourceDir, source)
		}
		if err != nil {
			return response, err
		}
		stoppedSource = true
	}
	step("migrate_backup", "Back up target data")
	if err = os.MkdirAll(backup, 0700); err != nil {
		return response, err
	}
	if err = os.Rename(target.DataDir, filepath.Join(backup, "data")); err != nil {
		return response, err
	}
	backedUp = true
	data["backup_dir"] = backup
	step("migrate_copy", "Copy source data")
	if compose {
		err = os.Mkdir(target.DataDir, 0700)
		if err == nil {
			size, skipped, _, err = layout.Data(ctx, service.localRunner(), target.DataDir)
		}
	} else {
		size, skipped, err = deploy.MigrationData(ctx, source.DataDir, target.DataDir)
	}
	if err != nil {
		return response, err
	}
	data["copied"], data["skipped"] = size, skipped
	step("migrate_config", "Configure target instance")
	if err = os.WriteFile(filepath.Join(target.DataDir, "config.yaml"), configBytes, 0600); err != nil {
		return response, err
	}
	step("migrate_disable_source", "Disable source autostart")
	if startup.Enabled {
		if err = deploy.ChangeAutostart(ctx, sourceDir, source, false, service.localRunner()); err != nil {
			return response, err
		}
		disabled = true
	}
	step("migrate_start", "Start and check target")
	if err = deploy.NativeStart(ctx, targetDir, target); err != nil {
		return response, err
	}
	startedTarget = true
	if err = deploy.WaitNativeHealth(ctx, target, service.deps.LocalHTTP); err != nil {
		return response, err
	}
	current, err := sourceStore.Read()
	if err != nil {
		return response, err
	}
	now := time.Now().UTC()
	current.MigratedTo, current.MigratedAt = targetDir, &now
	if err = sourceStore.Write(ctx, current); err != nil {
		return response, err
	}
	data["source_stopped"], data["source_autostart_disabled"] = true, true
	return response, nil
}
