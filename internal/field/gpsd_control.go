package field

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// Keep Web-started gpsd manageable across AquaSim restarts, including when
// the user cannot create a socket in /run.
func privateGPSDSocket() (string, error) {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		var err error
		dir, err = os.UserCacheDir()
		if err != nil {
			return "", fmt.Errorf("定位 gpsd 控制目录：%w", err)
		}
	}
	return filepath.Join(dir, "aquasim", "gpsd.sock"), nil
}

type gpsdAction string

const (
	gpsdAdd    gpsdAction = "+"
	gpsdRemove gpsdAction = "-"
)

var errControlRejected = errors.New("gpsd 拒绝设备管理请求")

func changeGPSDDevice(ctx context.Context, action gpsdAction, port string) error {
	if err := validateLocalGPSDevice(port); err != nil {
		return err
	}
	// gpsdctl's line protocol cannot represent whitespace within a path.
	if strings.IndexFunc(port, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return errors.New("gpsd 控制指令不支持此设备路径")
	}
	private, _ := privateGPSDSocket()
	var dialer net.Dialer
	for _, socket := range []string{private, os.Getenv("GPSD_SOCKET"), "/var/run/gpsd.sock"} {
		if socket == "" {
			continue
		}
		conn, err := dialer.DialContext(ctx, "unix", socket)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
			continue
		}
		if err != nil {
			return fmt.Errorf("无法连接 gpsd 控制套接字 %s：%w", socket, err)
		}
		defer conn.Close()
		return sendGPSDControl(ctx, conn, action, port)
	}
	return errors.New("当前 gpsd 没有可用的控制套接字。请在试验空闲时停止旧 gpsd，再从网页连接 GPS，或为已有服务启用 -F 控制套接字")
}

func sendGPSDControl(ctx context.Context, conn net.Conn, action gpsdAction, path string) error {
	stopCancel := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopCancel()
	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	if _, err := io.WriteString(conn, string(action)+path+"\r\n"); err != nil {
		return err
	}
	line, err := bufio.NewReader(conn).ReadSlice('\n')
	if err != nil {
		return fmt.Errorf("读取 gpsd 控制回复：%w", err)
	}
	// Older gpsd versions send plain OK, newer versions send a JSON ACK.
	var reply gpsdReply
	result := strings.TrimSpace(string(line))
	if json.Unmarshal(line, &reply) == nil {
		result = reply.Class
	}
	switch result {
	case "ACK", "OK":
		return nil
	case "ERROR":
		return fmt.Errorf("%w (%s%s)", errControlRejected, action, path)
	}
	return errors.New("无法识别 gpsd 控制回复")
}
