package field

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
)

func virtualGPSPort() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
	}
	return pseudoTerminal(filepath.Join(dir, "aquasim-virtual-gps", "port"))
}

func pseudoTerminal(path string) string {
	port, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Dir(port) != "/dev/pts" {
		return ""
	}
	if _, err = strconv.ParseUint(filepath.Base(port), 10, 32); err != nil {
		return ""
	}
	info, err := os.Stat(port)
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return ""
	}
	return port
}

// ConnectVirtualStation is used only by a server launched for the PTY demo.
func (m *Manager) ConnectVirtualStation(dir string) error {
	gps := pseudoTerminal(filepath.Join(dir, "gps"))
	clock := pseudoTerminal(filepath.Join(dir, "clock"))
	if gps == "" || clock == "" || gps == clock {
		return fmt.Errorf("虚拟站需要独立的 gps 和 clock 伪终端：%s", dir)
	}
	m.demoGPS, m.demoClock = gps, clock
	for _, c := range []Config{
		{Device: "gps", Port: gps, BaudRate: 9600, DataBits: 8, StopBits: 1, Parity: "none"},
		{Device: "atomic", Port: clock, BaudRate: 9600, DataBits: 8, StopBits: 1, Parity: "none"},
	} {
		if err := m.Connect(c); err != nil {
			return err
		}
	}
	return nil
}
