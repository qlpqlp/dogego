//go:build !windows

package childproc

import "os/exec"

// HideWindow is a no-op outside Windows.
func HideWindow(cmd *exec.Cmd) *exec.Cmd { return cmd }
