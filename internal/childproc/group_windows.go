//go:build windows

package childproc

import "os/exec"

// Windows CommandContext terminates the native process on timeout.
func Configure(cmd *exec.Cmd) {}
