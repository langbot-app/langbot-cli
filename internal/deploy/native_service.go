package deploy

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"github.com/langbot-app/langbot-cli/internal/i18n"
)

func NativeRunning(dir string) bool {
	// Probe an existing supervisor lock without creating one in a stopped deployment.
	flags := os.O_RDONLY
	switch runtime.GOOS {
	case "aix", "solaris", "illumos":
		flags = os.O_RDWR // Exclusive file locks require write access on these systems.
	}
	lock := flock.New(filepath.Join(dir, "native.run.lock"), flock.SetFlag(flags))
	locked, err := lock.TryLock()
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if locked {
		_ = lock.Unlock()
		return false
	}
	data, err := os.ReadFile(filepath.Join(dir, "native.pid"))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	return err == nil && nativePIDAlive(pid)
}

func SelectNativeManager(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if runtime.GOOS == "windows" {
		return "windows-run"
	}
	if runtime.GOOS == "darwin" {
		if current, err := user.Current(); err == nil {
			if _, err := runNativeCommand(ctx, exec.CommandContext(ctx, "launchctl", "print", "gui/"+current.Uid), nil); err == nil {
				return "launchd"
			}
		}
	}
	if runtime.GOOS == "linux" {
		args := []string{"show-environment"}
		if !currentUserIsRoot() {
			args = append([]string{"--user"}, args...)
		}
		if _, err := runNativeCommand(ctx, exec.CommandContext(ctx, "systemctl", args...), nil); err == nil {
			if currentUserIsRoot() {
				return "systemd"
			}
			return "systemd-user"
		}
	}
	return "process"
}

func nativeServiceName(record Record) string { return "langbot-" + record.DeploymentID }

func nativeServicePath(record Record) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch record.ServiceManager {
	case "systemd":
		return filepath.Join("/etc/systemd/system", nativeServiceName(record)+".service"), nil
	case "systemd-user":
		base, err := os.UserConfigDir()
		return filepath.Join(base, "systemd/user", nativeServiceName(record)+".service"), err
	case "launchd":
		return filepath.Join(home, "Library/LaunchAgents", nativeServiceName(record)+".plist"), nil
	}
	return "", nil
}

func xmlText(value string) string {
	var text strings.Builder
	_ = xml.EscapeText(&text, []byte(value))
	return text.String()
}

func nativeExecutable() (string, error) {
	binary, err := os.Executable()
	if err != nil {
		return "", err
	}
	if candidate, err := exec.LookPath("lbctl"); err == nil {
		currentInfo, currentErr := os.Stat(binary)
		candidateInfo, candidateErr := os.Stat(candidate)
		if currentErr == nil && candidateErr == nil && os.SameFile(currentInfo, candidateInfo) {
			return filepath.Abs(candidate)
		}
	}
	return binary, nil
}

func nativeSystemdUnit(binary, dir string, record Record) string {
	quote := func(value string) string { return strconv.Quote(strings.ReplaceAll(value, "%", "%%")) }
	target := "default.target"
	if record.ServiceManager == "systemd" {
		target = "multi-user.target"
	}
	return "[Unit]\nDescription=LangBot\nAfter=network-online.target\n[Service]\nType=simple\nExecStart=" + quote(binary) + " _native-run " + quote(dir) + "\nWorkingDirectory=" + strings.ReplaceAll(dir, "%", "%%") + "\nRestart=on-failure\nRestartSec=5\nKillMode=control-group\nTimeoutStopSec=30\n[Install]\nWantedBy=" + target + "\n"
}

func InstallNativeService(ctx context.Context, dir string, record Record) error {
	if record.Autostart != nil && !*record.Autostart {
		switch record.ServiceManager {
		case "windows-run":
			return removeNativeRun(record)
		case "launchd":
			return RemoveNativeService(ctx, record)
		case "schtasks":
			_, err := runNativeCommand(ctx, nativeAutostartToggle(ctx, record, false), nil)
			return err
		}
	}
	binary, err := nativeExecutable()
	if err != nil {
		return err
	}
	path, err := nativeServicePath(record)
	if err != nil {
		return err
	}
	var content string
	switch record.ServiceManager {
	case "systemd", "systemd-user":
		content = nativeSystemdUnit(binary, dir, record)
	case "launchd":
		content = `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>Label</key><string>` + xmlText(nativeServiceName(record)) + `</string><key>ProgramArguments</key><array><string>` + xmlText(binary) + `</string><string>_native-run</string><string>` + xmlText(dir) + `</string></array><key>RunAtLoad</key><true/><key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict></dict></plist>`
	case "schtasks":
		_, err := runNativeCommand(ctx, exec.CommandContext(ctx, "schtasks.exe", "/Create", "/F", "/SC", "ONLOGON", "/TN", nativeServiceName(record), "/TR", `"`+binary+`" _native-run "`+dir+`"`), nil)
		return err
	case "windows-run":
		return installNativeRun(record, binary, dir)
	case "process":
		return nil
	default:
		return errors.New(i18n.T("unknown native service manager"))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := writeAtomic(path, []byte(content), 0o600); err != nil {
		return err
	}
	if strings.HasPrefix(record.ServiceManager, "systemd") {
		if err := nativeSystemctl(ctx, record, "daemon-reload"); err != nil {
			return err
		}
		_, err := runNativeCommand(ctx, nativeAutostartToggle(ctx, record, record.Autostart == nil || *record.Autostart), nil)
		return err
	}
	return nil
}

func nativeSystemctl(ctx context.Context, record Record, args ...string) error {
	_, err := runNativeCommand(ctx, nativeSystemctlCommand(ctx, record, args...), nil)
	return err
}

func nativeSystemctlCommand(ctx context.Context, record Record, args ...string) *exec.Cmd {
	if record.ServiceManager == "systemd-user" {
		args = append([]string{"--user"}, args...)
	}
	return exec.CommandContext(ctx, "systemctl", args...)
}

func nativeStartManager(record Record) string {
	if record.Autostart != nil && !*record.Autostart && (record.ServiceManager == "launchd" || record.ServiceManager == "schtasks" || record.ServiceManager == "windows-run") {
		return "process"
	}
	return record.ServiceManager
}

// launchd delays a respawn by up to 10 seconds, and macOS scans a new binary
// before its first run, so the supervisor needs longer than on other systems.
const launchdReadyTimeout = 30 * time.Second

func launchdTarget(record Record) (domain, target string, err error) {
	current, err := user.Current()
	if err != nil {
		return "", "", err
	}
	domain = "gui/" + current.Uid
	return domain, domain + "/" + nativeServiceName(record), nil
}

// startLaunchd avoids "launchctl load", which exits 0 without starting anything
// when the job is already loaded or disabled.
func startLaunchd(ctx context.Context, record Record) (bool, error) {
	path, err := nativeServicePath(record)
	if err != nil {
		return false, err
	}
	domain, target, err := launchdTarget(record)
	if err != nil {
		return false, err
	}
	loaded := func() bool {
		_, err := exec.CommandContext(ctx, "launchctl", "print", target).Output()
		return err == nil
	}
	if loaded() {
		command := exec.CommandContext(ctx, "launchctl", "kickstart", target)
		_, err = runNativeCommand(ctx, command, nil)
		return command.Process != nil, err
	}
	// A disabled label cannot be bootstrapped; an explicit start enables it.
	_, _ = exec.CommandContext(ctx, "launchctl", "enable", target).Output()
	command := exec.CommandContext(ctx, "launchctl", "bootstrap", domain, path)
	if _, err = runNativeCommand(ctx, command, nil); err != nil && ctx.Err() == nil && !loaded() {
		return false, fmt.Errorf("%w: %w", errLaunchdRefused, err)
	}
	return command.Process != nil, err
}

// errLaunchdRefused means launchd did not take the job, so nothing of it can be running.
var errLaunchdRefused = errors.New("launchd refused the service")

// startDetached runs the supervisor without a platform service manager.
func startDetached(dir string) (bool, error) {
	binary, err := os.Executable()
	if err != nil {
		return false, err
	}
	command := exec.Command(binary, "_native-run", dir)
	detachNative(command)
	if err := command.Start(); err != nil {
		return false, err
	}
	return true, command.Process.Release()
}

// launchdState summarizes why launchd has not started the job.
func launchdState(ctx context.Context, record Record) string {
	_, target, err := launchdTarget(record)
	if err != nil {
		return ""
	}
	output, err := exec.CommandContext(ctx, "launchctl", "print", target).Output()
	if err != nil {
		return "not loaded"
	}
	return parseLaunchdState(string(output))
}

func parseLaunchdState(output string) string {
	var fields []string
	seen := map[string]bool{}
	for line := range strings.SplitSeq(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), " = ")
		if !ok || seen[key] {
			continue
		}
		switch key {
		case "state", "runs", "last exit code", "last terminating signal":
			seen[key] = true
			fields = append(fields, key+" = "+value)
		}
	}
	return strings.Join(fields, ", ")
}

func NativeStart(ctx context.Context, dir string, record Record) error {
	_, err := NativeStartWithDispatch(ctx, dir, record)
	return err
}

// NativeStartWithDispatch also reports whether a supervisor may already be starting or running.
func NativeStartWithDispatch(ctx context.Context, dir string, record Record) (bool, error) {
	if record.Uninstalled {
		return false, fmt.Errorf("deployment is uninstalled; reinstall this instance before starting")
	}
	record.ServiceManager = nativeStartManager(record)
	if record.ServiceManager == "windows-run" {
		if err := InstallNativeService(ctx, dir, record); err != nil {
			return false, err
		}
	}
	if NativeRunning(dir) {
		return true, nil
	}
	if err := CheckNativePorts(record); err != nil {
		return false, err
	}
	if err := os.Remove(filepath.Join(dir, "native.stop")); err != nil && !os.IsNotExist(err) {
		return false, err
	}
	var err error
	var dispatched bool
	var controller *exec.Cmd
	readyTimeout := 10 * time.Second
	switch record.ServiceManager {
	case "systemd", "systemd-user":
		controller = nativeSystemctlCommand(ctx, record, "start", nativeServiceName(record))
	case "launchd":
		dispatched, err = startLaunchd(ctx, record)
		readyTimeout = launchdReadyTimeout
		if errors.Is(err, errLaunchdRefused) {
			// The service can still run now; only starting it at login is lost.
			fmt.Fprintf(os.Stderr, i18n.T("macOS refused to register the startup service (%v). Starting LangBot directly; it will not start at login. Check System Settings > General > Login Items.")+"\n", err)
			dispatched, err = startDetached(dir)
		}
	case "schtasks":
		controller = exec.CommandContext(ctx, "schtasks.exe", "/Run", "/TN", nativeServiceName(record))
	case "process", "windows-run":
		dispatched, err = startDetached(dir)
	default:
		return false, errors.New(i18n.T("unknown native service manager"))
	}
	if controller != nil {
		_, err = runNativeCommand(ctx, controller, nil)
		// A controller that ran may have accepted the request even if its reply was lost.
		dispatched = controller.Process != nil
	}
	if err != nil {
		return dispatched, err
	}
	ready := time.NewTimer(readyTimeout)
	defer ready.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for !NativeRunning(dir) {
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case <-ready.C:
			err := fmt.Errorf(i18n.T("native supervisor did not start; inspect %s"), filepath.Join(dir, "logs", "langbot.log"))
			if record.ServiceManager == "launchd" {
				if state := launchdState(ctx, record); state != "" {
					err = fmt.Errorf("%w (launchd: %s)", err, state)
				}
			}
			return true, err
		case <-ticker.C:
		}
	}
	return true, nil
}

// NativeStopAfterDispatch requires evidence of a stopped target before restoring its data.
func NativeStopAfterDispatch(ctx context.Context, dir string, record Record) error {
	record.ServiceManager = nativeStartManager(record)
	if record.ServiceManager != "systemd" && record.ServiceManager != "systemd-user" {
		if !NativeRunning(dir) {
			return errors.New(i18n.T("The dispatched native supervisor has not been observed running"))
		}
		return NativeStop(ctx, dir, record)
	}
	unit := nativeServiceName(record)
	if err := nativeSystemctl(ctx, record, "stop", unit); err != nil {
		return err
	}
	state, err := nativeSystemctlCommand(ctx, record, "show", "--all", "--property=ActiveState,Job", unit).Output()
	if err != nil {
		return err
	}
	if !nativeSystemdStopped(string(state)) {
		return errors.New(i18n.T("The service manager did not confirm an inactive target without a pending job"))
	}
	return waitNativeExit(ctx, func() (bool, error) { return !NativeRunning(dir), nil })
}

func nativeSystemdStopped(state string) bool {
	var inactive, idle bool
	for line := range strings.SplitSeq(strings.TrimSpace(state), "\n") {
		switch strings.TrimSpace(line) {
		case "ActiveState=inactive":
			inactive = true
		case "Job=", "Job=0":
			idle = true
		default:
			return false
		}
	}
	return inactive && idle
}

func NativeStop(ctx context.Context, dir string, record Record) error {
	if runtime.GOOS == "windows" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	wait, closeHandles, err := nativeStopWaiter(dir)
	if err != nil {
		return err
	}
	defer closeHandles()
	if record.ServiceManager == "windows-run" {
		if err := removeNativeRun(record); err != nil {
			return err
		}
	}
	switch record.ServiceManager {
	case "systemd", "systemd-user":
		// An install that failed before install_service has no unit to stop;
		// "systemctl stop" would fail and make the deployment impossible to uninstall.
		if NativeRunning(dir) || nativeUnitInstalled(record) {
			if err := nativeSystemctl(ctx, record, "stop", nativeServiceName(record)); err != nil {
				return err
			}
		}
	case "launchd":
		_, target, err := launchdTarget(record)
		if err != nil {
			return err
		}
		// A loaded job that is not running still has to be removed: launchd would
		// keep respawning a failing supervisor after lbctl reported it stopped.
		if _, err := exec.CommandContext(ctx, "launchctl", "print", target).Output(); err == nil {
			if _, err := runNativeCommand(ctx, exec.CommandContext(ctx, "launchctl", "bootout", target), nil); err != nil {
				return err
			}
		} else if NativeRunning(dir) {
			if err := writeAtomic(filepath.Join(dir, "native.stop"), []byte("stop"), 0o600); err != nil {
				return err
			}
		}
	default:
		if !NativeRunning(dir) {
			return wait(ctx)
		}
		if err := writeAtomic(filepath.Join(dir, "native.stop"), []byte("stop"), 0o600); err != nil {
			return err
		}
	}
	if err := waitNativeExit(ctx, func() (bool, error) { return !NativeRunning(dir), nil }); err != nil {
		return err
	}
	return wait(ctx)
}

// nativeUnitInstalled reports false only when the unit file is confirmed absent.
func nativeUnitInstalled(record Record) bool {
	path, err := nativeServicePath(record)
	if err != nil {
		return true
	}
	_, err = os.Lstat(path)
	return !os.IsNotExist(err)
}

func RemoveNativeService(ctx context.Context, record Record) error {
	if record.ServiceManager == "windows-run" {
		return removeNativeRun(record)
	}
	if strings.HasPrefix(record.ServiceManager, "systemd") {
		if !nativeUnitInstalled(record) {
			return nil
		}
		if err := nativeSystemctl(ctx, record, "disable", nativeServiceName(record)); err != nil {
			return err
		}
	}
	if record.ServiceManager == "schtasks" {
		if NativeInstallManager(record) != "schtasks" {
			return nil
		}
		_, err := runNativeCommand(ctx, exec.CommandContext(ctx, "schtasks.exe", "/Delete", "/F", "/TN", nativeServiceName(record)), nil)
		return err
	}
	path, err := nativeServicePath(record)
	if err != nil {
		return err
	}
	if path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if strings.HasPrefix(record.ServiceManager, "systemd") {
		return nativeSystemctl(ctx, record, "daemon-reload")
	}
	return nil
}

const nativeLogArchives = 3

type rotatingLog struct {
	mu   sync.Mutex
	path string
	file *os.File
	size int64
}

func (log *rotatingLog) Write(data []byte) (int, error) {
	log.mu.Lock()
	defer log.mu.Unlock()
	if log.file == nil || log.size+int64(len(data)) > 10<<20 {
		if log.file != nil {
			if err := log.file.Close(); err != nil {
				return 0, err
			}
			_ = os.Remove(log.path + "." + strconv.Itoa(nativeLogArchives))
			for archive := nativeLogArchives; archive > 1; archive-- {
				_ = os.Rename(log.path+"."+strconv.Itoa(archive-1), log.path+"."+strconv.Itoa(archive))
			}
			if err := os.Rename(log.path, log.path+".1"); err != nil {
				return 0, err
			}
		}
		var err error
		log.file, err = os.OpenFile(log.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return 0, err
		}
		info, err := log.file.Stat()
		if err != nil {
			return 0, err
		}
		log.size = info.Size()
	}
	count, err := log.file.Write(data)
	log.size += int64(count)
	return count, err
}

func NativeServe(ctx context.Context, dir, version string) error {
	if err := releaseNativeConsole(); err != nil {
		return err
	}
	record, err := (Store{Dir: dir}).Read()
	if err != nil {
		return err
	}
	if record.Driver != DriverNative {
		return errors.New(i18n.T("not a native deployment"))
	}
	lock := flock.New(filepath.Join(dir, "native.run.lock"))
	locked, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !locked {
		return errors.New(i18n.T("native instance already running"))
	}
	defer lock.Unlock()
	if err := CheckNativePorts(record); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, "native.stop")); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	log := &rotatingLog{path: filepath.Join(dir, "logs", "langbot.log")}
	defer func() {
		if log.file != nil {
			_ = log.file.Close()
		}
	}()
	command := exec.CommandContext(ctx, NativePython(dir, record.CoreVersion), "-m", "langbot")
	command.Dir, command.Env, command.Stdout, command.Stderr = dir, NativeEnvironment(record), log, log
	configureNativeChild(command)
	if err := command.Start(); err != nil {
		fmt.Fprintln(log, err)
		return err
	}
	pidPath := filepath.Join(dir, "native.pid")
	if err := writeAtomic(pidPath, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		cancel()
		_ = command.Wait()
		return err
	}
	defer os.Remove(pidPath)
	runtimeDone := make(chan struct{})
	go func() {
		defer close(runtimeDone)
		superviseLocal(ctx, dir, record.Port, version, log, 2*time.Second)
	}()
	defer func() { cancel(); <-runtimeDone }()
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			cancel()
			<-done
			return nil
		case <-ticker.C:
			if _, err := os.Stat(filepath.Join(dir, "native.stop")); err == nil {
				cancel()
				<-done
				return nil
			}
		}
	}
}

// nativeLogTailStart counts backwards across one segment of the retained byte stream.
func nativeLogTailStart(ctx context.Context, file *os.File, size int64, tail int, newest bool) (int64, int, error) {
	var block [32 << 10]byte
	for end := size; end > 0; {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		start := max(0, end-int64(len(block)))
		part := block[:end-start]
		if _, err := file.ReadAt(part, start); err != nil {
			return 0, 0, err
		}
		// A final newline terminates the last line; it does not start another line.
		if newest && end == size && part[len(part)-1] == '\n' {
			part = part[:len(part)-1]
		}
		for i := len(part) - 1; i >= 0; i-- {
			if part[i] == '\n' {
				tail--
				if tail == 0 {
					return start + int64(i) + 1, 0, nil
				}
			}
		}
		end = start
	}
	return 0, tail, nil
}

type nativeLogFiles [nativeLogArchives + 1]struct {
	file *os.File
	info os.FileInfo
	err  error
}

func openNativeLogFiles(path string) (logs nativeLogFiles) {
	// Pin oldest first: even if another rotation occurs between two opens,
	// a later handle cannot point to an older generation than the previous one.
	for archive := nativeLogArchives; archive >= 0; archive-- {
		name := path
		if archive > 0 {
			name += "." + strconv.Itoa(archive)
		}
		log := &logs[archive]
		log.file, log.info, log.err = openNativeLog(name)
	}
	return logs
}

func (logs *nativeLogFiles) close() {
	for _, log := range logs {
		if log.file != nil {
			log.file.Close()
		}
	}
}

func writeNativeLogTail(ctx context.Context, path string, out io.Writer, tail int, follow bool) (active os.FileInfo, partial bool, err error) {
	logs := openNativeLogFiles(path)
	defer logs.close()
	var seen []os.FileInfo
	var parts []io.Reader // newest first
	var gap bool
	active = logs[0].info
	for archive, log := range logs {
		if tail == 0 {
			break
		}
		if log.err != nil {
			return nil, false, log.err
		}
		file, info := log.file, log.info
		if file == nil {
			gap = gap || archive > 0
			continue
		}
		if slices.ContainsFunc(seen, func(old os.FileInfo) bool { return os.SameFile(old, info) }) {
			continue
		}
		seen = append(seen, info)
		size := info.Size()
		if size == 0 {
			continue
		}
		var last [1]byte
		if _, err := file.ReadAt(last[:], size-1); err != nil {
			return nil, false, err
		}
		newest := len(parts) == 0
		// Rotation can split a line across adjacent files. Only supply a
		// separator at a gap, or to finish the last record of a one-shot read.
		if last[0] != '\n' && (gap || newest && !follow) {
			if !newest {
				tail--
				if tail == 0 {
					break
				}
			}
			parts = append(parts, strings.NewReader("\n"))
		} else if newest {
			partial = last[0] != '\n'
		}
		start, remaining, err := nativeLogTailStart(ctx, file, size, tail, newest)
		if err != nil {
			return nil, false, err
		}
		parts = append(parts, io.NewSectionReader(file, start, size-start))
		tail, gap = remaining, false
	}
	slices.Reverse(parts)
	_, err = io.Copy(out, contextReader{ctx: ctx, Reader: io.MultiReader(parts...)})
	return active, partial, err
}

func openNativeLog(path string) (*os.File, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) || err == nil && !info.Mode().IsRegular() {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	file, err := openNativeFileNoFollow(path)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

// Continue from the previous active file only when its identity and every
// intervening generation are available. A manual replacement has no such chain.
func (logs *nativeLogFiles) continueFrom(ctx context.Context, out io.Writer, previous os.FileInfo, offset int64, partial *bool) (bool, error) {
	for i := 1; i < len(logs); i++ {
		old := logs[i]
		if old.err != nil || old.file == nil {
			return false, old.err
		}
		for j := range i {
			if os.SameFile(old.info, logs[j].info) {
				return false, nil
			}
		}
		if !os.SameFile(previous, old.info) {
			continue
		}
		if old.info.Size() < offset {
			return false, nil
		}
		for ; i > 0; i-- {
			log := logs[i]
			if err := writeNativeLogDelta(ctx, out, log.file, offset, log.info.Size(), partial); err != nil {
				return false, err
			}
			offset = 0
		}
		return true, nil
	}
	return false, nil
}

func writeNativeLogDelta(ctx context.Context, out io.Writer, file *os.File, offset, size int64, partial *bool) error {
	if size == offset {
		return nil
	}
	var last [1]byte
	if _, err := file.ReadAt(last[:], size-1); err != nil {
		return err
	}
	*partial = last[0] != '\n'
	n, err := io.Copy(out, contextReader{ctx: ctx, Reader: io.NewSectionReader(file, offset, size-offset)})
	if err == nil && n != size-offset {
		return io.ErrUnexpectedEOF
	}
	return err
}

func NativeLogs(ctx context.Context, dir string, out io.Writer, tail int, follow bool) error {
	path := filepath.Join(dir, "logs", "langbot.log")
	info, partial, err := writeNativeLogTail(ctx, path, out, tail, follow)
	if err != nil || !follow {
		return err
	}
	var offset int64
	if info != nil {
		offset = info.Size()
	}
	read := func() error {
		file, current, err := openNativeLog(path)
		if err != nil || file == nil {
			return err
		}
		defer file.Close()
		size := current.Size()
		if info != nil && (!os.SameFile(info, current) || size < offset) {
			var connected bool
			if !os.SameFile(info, current) {
				logs := openNativeLogFiles(path)
				defer logs.close()
				if logs[0].err != nil {
					return logs[0].err
				}
				if logs[0].file == nil || !os.SameFile(current, logs[0].info) {
					return nil // It rotated again while opening the archives. Retry next tick.
				}
				connected, err = logs.continueFrom(ctx, out, info, offset, &partial)
				if err != nil {
					return err
				}
			}
			if !connected && partial {
				if _, err := io.Copy(out, strings.NewReader("\n")); err != nil {
					return err
				}
				partial = false
			}
			offset = 0
		}
		info = current
		if err := writeNativeLogDelta(ctx, out, file, offset, size, &partial); err != nil {
			return err
		}
		offset = size
		return nil
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := read(); err != nil {
				return err
			}
		}
	}
}
