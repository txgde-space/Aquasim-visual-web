//go:build linux

package fieldtrials

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// A tty keeps line buffering, colour and carriage-return progress from native tools.
// Only the output is attached. The web viewer cannot supply input to the script.
func openOutputTTY() (master, slave *os.File, err error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err == nil {
		err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0)
	}
	if err == nil {
		slave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	}
	if err != nil {
		unix.Close(fd)
		return nil, nil, err
	}
	_ = unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80})
	return os.NewFile(uintptr(fd), "/dev/ptmx"), slave, nil
}

func startWithOutput(cmd *exec.Cmd, output *os.File) (func() error, error) {
	m, tty, err := openOutputTTY()
	if err != nil {
		return startWithFile(cmd, output)
	}
	// The Web terminal supports ANSI even when the parent service runs headless.
	cmd.Env = slices.DeleteFunc(cmd.Environ(), func(v string) bool { return strings.HasPrefix(v, "NO_COLOR=") })
	cmd.Env = append(cmd.Env, "TERM=xterm-256color", "COLORTERM=truecolor")
	cmd.Stdout, cmd.Stderr = tty, tty
	err = cmd.Start()
	tty.Close()
	if err != nil {
		m.Close()
		return nil, err
	}
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(output, m)
		done <- err
	}()
	return func() error {
		// A detached descendant may still hold the tty after the launch script exits.
		_ = m.SetReadDeadline(time.Now().Add(time.Second))
		err := <-done
		m.Close()
		if errors.Is(err, unix.EIO) || errors.Is(err, os.ErrDeadlineExceeded) {
			return nil
		}
		return err
	}, nil
}
