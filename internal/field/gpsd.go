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
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const gpsdPort = "2947"

// Keep the handshake's buffered reader: the first fix may arrive in the same
// TCP read as the WATCH acknowledgement.
type gpsdStream struct {
	net.Conn
	reader *bufio.Reader
	device string
}

func (s *gpsdStream) Read(b []byte) (int, error) { return s.reader.Read(b) }

type gpsdReply struct {
	Class   string
	Message string
	Enable  bool
	NMEA    bool
	Devices []struct{ Path string }
}

func (s *gpsdStream) reply(classes ...string) (gpsdReply, error) {
	line, err := s.reader.ReadSlice('\n')
	var reply gpsdReply
	if err != nil {
		return reply, err
	}
	if err := json.Unmarshal(line, &reply); err != nil {
		return reply, err
	}
	if reply.Class == "ERROR" {
		return reply, errors.New(reply.Message)
	}
	if !slices.Contains(classes, reply.Class) {
		return reply, fmt.Errorf("期望 %v，收到 %q", classes, reply.Class)
	}
	return reply, nil
}

type gpsdClient struct {
	port   string
	dial   func(context.Context, string, string) (net.Conn, error)
	claim  func(string) (io.Closer, error)
	launch func(context.Context, string, Config) error
}

func localGPSD() gpsdClient {
	dialer := &net.Dialer{Timeout: 500 * time.Millisecond}
	return gpsdClient{gpsdPort, dialer.DialContext, claimGPSDStart, launchGPSD}
}

func claimGPSDStart(port string) (io.Closer, error) {
	if runtime.GOOS != "linux" {
		return nil, errors.New("此平台需先启动 gpsd；共享启动锁需要 Linux")
	}
	return net.ListenUnixgram("unixgram", &net.UnixAddr{Net: "unixgram", Name: "@ns3-gpsd-start-" + port})
}

func launchGPSD(ctx context.Context, port string, c Config) error {
	path, err := filepath.EvalSymlinks(c.Port)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(path, "/dev/") {
		return errors.New("GPS 串口必须位于 /dev 下")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		return fmt.Errorf("%s 不是字符设备", c.Port)
	}
	// gpsd daemonizes. Wait only for its short-lived launcher. The daemon
	// survives Web disconnects and does not inherit the abstract socket.
	cmd := exec.CommandContext(ctx, "gpsd", "-S", port, "-s", strconv.Itoa(c.BaudRate), "--", c.Port)
	cmd.WaitDelay = 300 * time.Millisecond
	_, err = cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return fmt.Errorf("%w: %s", err, bounded(strings.TrimSpace(string(exit.Stderr))))
	}
	return err
}

func (g gpsdClient) connect(ctx context.Context, c Config, portBusy bool) (*gpsdStream, error) {
	addr := net.JoinHostPort("127.0.0.1", g.port)
	var lock io.Closer
	defer func() {
		if lock != nil {
			lock.Close()
		}
	}()
	launched := false
	for {
		conn, err := g.dial(ctx, "tcp", addr)
		if err == nil {
			return subscribeGPSD(ctx, conn, c.Port)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("等待 gpsd %s 就绪: %w", addr, ctx.Err())
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("连接 gpsd %s: %w", addr, err)
		}
		if lock == nil {
			candidate, err := g.claim(g.port)
			if err == nil {
				lock = candidate
				continue // Recheck the TCP endpoint after obtaining ns-3's lock.
			}
			if !errors.Is(err, syscall.EADDRINUSE) {
				return nil, fmt.Errorf("获取 gpsd 启动锁: %w", err)
			}
		} else if !launched {
			if c.Port == "" {
				return nil, errors.New("gpsd 尚未启动，请选择 GPS 串口并设置波特率")
			}
			if !strings.HasPrefix(c.Port, "/dev/") || len(c.Port) > 256 || strings.ContainsAny(c.Port, "\x00\r\n") {
				return nil, errors.New("GPS 串口路径无效")
			}
			if c.BaudRate < 300 || c.BaudRate > 4000000 {
				return nil, errors.New("GPS 波特率必须为 300–4000000")
			}
			if portBusy {
				return nil, errors.New("所选 GPS 串口已被占用")
			}
			if err := g.launch(ctx, g.port, c); err != nil {
				return nil, fmt.Errorf("启动 gpsd (%s, %d baud): %w", c.Port, c.BaudRate, err)
			}
			launched = true
			continue
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("等待 gpsd %s 就绪: %w", addr, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func subscribeGPSD(ctx context.Context, conn net.Conn, preferredPort string) (*gpsdStream, error) {
	stopCancel := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopCancel()
	var err error
	stream := &gpsdStream{Conn: conn, reader: bufio.NewReaderSize(conn, 64*1024)}
	if err = conn.SetDeadline(time.Now().Add(2 * time.Second)); err == nil {
		err = stream.subscribe(preferredPort)
	}
	if err == nil {
		err = conn.SetDeadline(time.Time{})
	}
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("gpsd 连接失败: %w", err)
	}
	return stream, nil
}

var errGPSDeviceMissing = errors.New("gpsd 未注册所选设备")

func (s *gpsdStream) subscribe(preferredPort string) error {
	if _, err := s.reply("VERSION"); err != nil {
		return err
	}
	if _, err := io.WriteString(s.Conn, "?DEVICES;\n"); err != nil {
		return err
	}
	devices, err := s.reply("DEVICES")
	if err != nil {
		return err
	}
	if preferredPort != "" {
		for _, device := range devices.Devices {
			if device.Path != "" && portKey(device.Path) == portKey(preferredPort) {
				s.device = device.Path
				break
			}
		}
		if s.device == "" {
			return fmt.Errorf("%w：%s", errGPSDeviceMissing, preferredPort)
		}
	} else if len(devices.Devices) > 0 {
		s.device = devices.Devices[0].Path
	}
	policy := struct {
		Enable bool   `json:"enable"`
		NMEA   bool   `json:"nmea"`
		Device string `json:"device,omitempty"`
	}{true, true, s.device}
	data, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.Conn, "?WATCH=%s;\n", data); err != nil {
		return err
	}
	// gpsd sends its DEVICES report before acknowledging WATCH.
	reply, err := s.reply("DEVICES", "WATCH")
	if err == nil && reply.Class == "DEVICES" {
		reply, err = s.reply("WATCH")
	}
	if err == nil && (!reply.Enable || !reply.NMEA) {
		return errors.New("gpsd 未启用 NMEA 数据流")
	}
	return err
}
