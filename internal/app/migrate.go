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

func (service *Service) Migrate(ctx context.Context, from, to string, dry bool, timeoutValue string, timeoutSet bool) (response Result, failure error) {
	defer func() {
		if failure != nil && response.Data == nil {
			response.Data = map[string]any{"failed_step": "migrate_preflight", "rolled_back": false}
			cause := result.AsError(nativeMutationError(failure))
			failure = result.New(cause.Kind, "migrate_preflight: "+cause.Message)
		}
	}()
	if timeoutSet {
		timeout, err := operationTimeout(timeoutValue, true, 0)
		if err != nil {
			return Result{}, err
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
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
	var currentStep string
	step := func(id, title string) {
		currentStep = id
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
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	data := map[string]any{"source": map[string]any{"dir": sourceDir, "name": source.Name, "driver": source.Driver, "core_version": source.CoreVersion, "was_running": sourceRunning}, "target": map[string]any{"dir": targetDir, "name": target.Name, "core_version": target.CoreVersion}, "copied": size, "skipped": skipped, "warnings": warnings, "source_stopped": false, "source_autostart_disabled": false, "backup_dir": "", "rollback_command": "lbctl stop --dir " + nativeShellQuote(targetDir) + " && lbctl start --dir " + nativeShellQuote(sourceDir)}
	response = Result{Data: data}
	if startup.Enabled {
		data["rollback_command"] = data["rollback_command"].(string) + " && lbctl autostart enable --dir " + nativeShellQuote(sourceDir)
	}
	if dry {
		return response, nil
	}
	backup := filepath.Join(targetDir, "backups", "pre-migrate-"+time.Now().UTC().Format("20060102T150405.000000000Z"))
	var stoppedTarget, stoppedSource, backedUp, targetDispatched, disabled bool
	defer func() {
		if failure == nil {
			return
		}
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer cancel()
		var rollbackErr error
		var restored, restarted bool
		defer func() {
			cause := result.AsError(nativeMutationError(failure))
			data["failed_step"] = currentStep
			data["rolled_back"] = rollbackErr == nil && (stoppedTarget || stoppedSource || backedUp || disabled)
			msg := fmt.Sprintf(i18n.T("%s: %s; target data restored: %t; source restarted: %t"), currentStep, cause.Message, restored, restarted)
			if rollbackErr != nil {
				failure = result.New("recovery_required", msg+fmt.Sprintf(i18n.T("; rollback failed: %v"), rollbackErr))
			} else {
				failure = result.New(cause.Kind, msg)
			}
		}()
		if targetDispatched {
			if err := deploy.NativeStopAfterDispatch(recovery, targetDir, target); err != nil {
				delete(data, "rollback_command")
				data["source_stopped"] = stoppedSource || !sourceRunning
				data["source_autostart_disabled"] = disabled
				rollbackErr = fmt.Errorf(i18n.T("Keep the source stopped. Cancel any pending startup and confirm the target at %s is stopped. Then preserve its migrated data and restore its original data from %s before restarting the source if previously running: %w"), targetDir, filepath.Join(backup, "data"), err)
				return
			}
		}
		if backedUp {
			if _, err := os.Stat(target.DataDir); err == nil {
				if err = os.Rename(target.DataDir, filepath.Join(backup, "failed-data")); err != nil {
					rollbackErr = err
					return
				}
			}
			if err := os.Rename(filepath.Join(backup, "data"), target.DataDir); err != nil {
				rollbackErr = err
				return
			}
			restored = true
		}
		if disabled {
			rollbackErr = deploy.ChangeAutostart(recovery, sourceDir, source, true, service.localRunner())
		}
		if stoppedSource {
			var restartErr error
			if compose {
				_, restartErr = service.localRunner().Compose(recovery, source, "start")
			} else {
				restartErr = deploy.NativeStart(recovery, sourceDir, source)
			}
			restarted = restartErr == nil
			rollbackErr = errors.Join(rollbackErr, restartErr)
		}
		if stoppedTarget {
			rollbackErr = errors.Join(rollbackErr, deploy.NativeStart(recovery, targetDir, target))
		}
	}()
	step("migrate_stop", "Stop target and source")
	stopCtx, stopCancel := context.WithTimeout(ctx, lifecycleTimeout("stop"))
	defer stopCancel()
	if targetRunning {
		if err = deploy.NativeStop(stopCtx, targetDir, target); err != nil {
			return response, err
		}
		stoppedTarget = true
	}
	if sourceRunning {
		if compose {
			_, err = service.localRunner().Compose(stopCtx, source, "stop")
		} else {
			err = deploy.NativeStop(stopCtx, sourceDir, source)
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
	startCtx, startCancel := context.WithTimeout(ctx, 15*time.Minute)
	defer startCancel()
	if err = startCtx.Err(); err != nil {
		return response, err
	}
	if targetDispatched, err = deploy.NativeStartWithDispatch(startCtx, targetDir, target); err != nil {
		return response, err
	}
	if err = deploy.WaitNativeHealth(startCtx, target, service.deps.LocalHTTP); err != nil {
		return response, err
	}
	step("migrate_record", "Record migration destination")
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
