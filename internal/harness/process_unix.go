//go:build unix

package harness

import (
	"os/exec"
	"sync"
	"syscall"
)

func configureProcess(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func ownProcess(cmd *exec.Cmd) (func(), error) {
	group := -cmd.Process.Pid
	return sync.OnceFunc(func() { _ = syscall.Kill(group, syscall.SIGKILL) }), nil
}
