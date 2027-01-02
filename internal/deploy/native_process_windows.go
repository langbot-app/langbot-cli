package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/langbot-app/langbot-cli/internal/i18n"
	"golang.org/x/sys/windows"
)

func nativeRemovalRetryable(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

func openNativeFileNoFollow(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// Allow the writer to rename a log while tail holds its snapshot. Open a
	// reparse point itself so the subsequent regular-file check cannot follow it.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

func nativeStopWaiter(dir string) (func(context.Context) error, func(), error) {
	file, err := os.Open(filepath.Join(dir, "native.pid"))
	if os.IsNotExist(err) {
		return func(context.Context) error { return nil }, func() {}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	pid, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 32)
	if err != nil || pid == 0 {
		return nil, nil, fmt.Errorf(i18n.T("invalid native supervisor PID: %s"), strings.TrimSpace(string(data)))
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, nil, err
	}
	defer windows.CloseHandle(snapshot)
	children := make(map[uint32][]uint32)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		children[entry.ParentProcessID] = append(children[entry.ParentProcessID], entry.ProcessID)
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, nil, err
	}
	return nativeProcessWaiter(uint32(pid), info.ModTime().UnixNano(), children)
}

// nativeExitGrace is how long the LangBot process tree may take to exit by itself
// once the supervisor stops it. taskkill can miss a child, and the Plugin Runtime
// of Core 4.12.4 and earlier keeps running (and keeps its debug port) after Core is gone.
var nativeExitGrace = 10 * time.Second

func nativeProcessWaiter(pid uint32, pidWritten int64, children map[uint32][]uint32) (func(context.Context) error, func(), error) {
	type processHandle struct {
		pid    uint32
		handle windows.Handle
	}
	var handles []processHandle
	closeHandles := func() {
		for _, process := range handles {
			windows.CloseHandle(process.handle)
		}
	}
	wait := func(ctx context.Context) error {
		var pendingPID uint32
		deadline := time.Now().Add(nativeExitGrace)
		terminated := false
		err := waitNativeExit(ctx, func() (bool, error) {
			pendingPID = 0
			for _, process := range handles {
				status, err := windows.WaitForSingleObject(process.handle, 0)
				if err != nil {
					return false, err
				}
				if status == windows.WAIT_OBJECT_0 {
					continue
				}
				if pendingPID == 0 {
					pendingPID = process.pid
				}
				if !terminated && time.Now().After(deadline) {
					// Terminate through the handle opened before the stop: a
					// recycled PID can never be hit. A refusal is reported as
					// the process that has not exited.
					_ = windows.TerminateProcess(process.handle, 1)
				}
			}
			if pendingPID != 0 && time.Now().After(deadline) {
				terminated = true
			}
			return pendingPID == 0, nil
		})
		if err != nil && pendingPID != 0 {
			return fmt.Errorf(i18n.T("LangBot process %d has not exited: %w"), pendingPID, err)
		}
		return err
	}
	type candidate struct {
		pid           uint32
		parentStarted int64
	}
	pending := []candidate{{pid: pid}}
	seen := make(map[uint32]bool)
	for len(pending) > 0 {
		current := pending[0]
		pending = pending[1:]
		if seen[current.pid] {
			continue
		}
		seen[current.pid] = true
		access := uint32(windows.SYNCHRONIZE | windows.PROCESS_QUERY_LIMITED_INFORMATION)
		handle, err := windows.OpenProcess(access|windows.PROCESS_TERMINATE, false, current.pid)
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			handle, err = windows.OpenProcess(access, false, current.pid)
		}
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) || (current.pid == pid && errors.Is(err, windows.ERROR_ACCESS_DENIED)) {
			continue
		}
		if err != nil {
			closeHandles()
			return nil, nil, err
		}
		var created, exited, kernel, user windows.Filetime
		if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
			windows.CloseHandle(handle)
			closeHandles()
			return nil, nil, err
		}
		if created.Nanoseconds() < current.parentStarted || (current.pid == pid && created.Nanoseconds() > pidWritten) {
			windows.CloseHandle(handle)
			continue
		}
		handles = append(handles, processHandle{pid: current.pid, handle: handle})
		for _, child := range children[current.pid] {
			pending = append(pending, candidate{pid: child, parentStarted: created.Nanoseconds()})
		}
	}
	return wait, closeHandles, nil
}

func releaseNativeConsole() error {
	result, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("FreeConsole").Call()
	if result == 0 {
		return fmt.Errorf(i18n.T("FreeConsole: %w"), err)
	}
	return nil
}

func hideNativeConsole(command *exec.Cmd) {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

func detachNative(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS}
}

func nativePIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	var code uint32
	return windows.GetExitCodeProcess(handle, &code) == nil && code == 259
}

func configureNativeChild(command *exec.Cmd) {
	configureCommandCancellation(command)
	hideNativeConsole(command)
}
