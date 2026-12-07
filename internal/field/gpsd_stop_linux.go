//go:build linux

package field

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Identify the accepted connection, not the listener: systemd may own the
// listener and other gpsd instances may be serving unrelated receivers.
func gpsdPeerSocket(conn net.Conn) (string, error) {
	client, ok := conn.LocalAddr().(*net.TCPAddr)
	server, ok2 := conn.RemoteAddr().(*net.TCPAddr)
	if !ok || !ok2 || !client.IP.IsLoopback() || !server.IP.IsLoopback() {
		return "", errors.New("GPS 连接不是本机 TCP 连接")
	}
	for _, file := range []string{"tcp", "tcp6"} {
		f, err := os.Open("/proc/net/" + file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		local, remote := procTCPAddr(server, file == "tcp6"), procTCPAddr(client, file == "tcp6")
		scan := bufio.NewScanner(f)
		for scan.Scan() {
			fields := strings.Fields(scan.Text())
			if len(fields) > 9 && fields[1] == local && fields[2] == remote && fields[3] == "01" && fields[9] != "0" {
				f.Close()
				return "socket:[" + fields[9] + "]", nil
			}
		}
		f.Close()
		if err := scan.Err(); err != nil {
			return "", err
		}
	}
	return "", errors.New("找不到当前 GPS 连接对应的服务端套接字")
}

func procTCPAddr(addr *net.TCPAddr, ipv6 bool) string {
	ip := addr.IP.To4()
	if ipv6 {
		ip = addr.IP.To16()
	}
	var s strings.Builder
	for len(ip) >= 4 {
		fmt.Fprintf(&s, "%08X", binary.NativeEndian.Uint32(ip[:4]))
		ip = ip[4:]
	}
	fmt.Fprintf(&s, ":%04X", addr.Port)
	return s.String()
}

func stopSharedGPSD(conn net.Conn) error {
	socket, err := gpsdPeerSocket(conn)
	if err != nil {
		return err
	}
	processes, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	for _, entry := range processes {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 || pid == os.Getpid() {
			continue
		}
		dir := filepath.Join("/proc", entry.Name())
		// Cheap prefilter before opening the stable process handle.
		comm, err := os.ReadFile(filepath.Join(dir, "comm"))
		if err != nil || strings.TrimSpace(string(comm)) != "gpsd" {
			continue
		}
		fd, err := unix.PidfdOpen(pid, 0)
		if errors.Is(err, unix.ESRCH) {
			continue
		}
		if err != nil {
			return fmt.Errorf("获取 gpsd 进程句柄：%w", err)
		}
		exe, _ := os.Readlink(filepath.Join(dir, "exe"))
		if filepath.Base(strings.TrimSuffix(exe, " (deleted)")) == "gpsd" && processOwnsSocket(dir, socket) {
			defer unix.Close(fd)
			return terminateGPSDPeer(fd)
		}
		unix.Close(fd)
	}
	return errors.New("无法核实当前连接的 gpsd 进程，请检查服务账号查看该进程及其套接字的权限")
}

func processOwnsSocket(dir, socket string) bool {
	fds, _ := os.ReadDir(filepath.Join(dir, "fd"))
	for _, fd := range fds {
		if target, _ := os.Readlink(filepath.Join(dir, "fd", fd.Name())); target == socket {
			return true
		}
	}
	return false
}

func terminateGPSDPeer(fd int) error {
	for _, signal := range []unix.Signal{unix.SIGTERM, unix.SIGKILL} {
		err := unix.PidfdSendSignal(fd, signal, nil, 0)
		if errors.Is(err, unix.ESRCH) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("向共享 gpsd 发送 %s：%w", signal, err)
		}
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, int(time.Until(deadline).Milliseconds()+1))
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if err != nil {
				return err
			}
			if n > 0 {
				return nil
			}
		}
	}
	return errors.New("等待共享 gpsd 退出超时")
}
