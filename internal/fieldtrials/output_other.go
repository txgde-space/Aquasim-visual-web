//go:build !linux

package fieldtrials

import (
	"os"
	"os/exec"
)

func startWithOutput(cmd *exec.Cmd, output *os.File) (func() error, error) {
	return startWithFile(cmd, output)
}
