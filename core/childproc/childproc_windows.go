//go:build windows

package childproc

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// HideWindow starts cmd without a console window. A GUI-subsystem parent has no
// console to share, so console children would otherwise each get a visible one.
func HideWindow(cmd *exec.Cmd) *exec.Cmd {
	if cmd == nil {
		return nil
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
	return cmd
}
