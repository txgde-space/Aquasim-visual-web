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
	"sync"
	"syscall"
	"time"
)

const gpsdPort = "2947"

// Keep the handshake's buffered reader: the first fix may arrive in the same
// TCP read as the WATCH acknowledgement.
type gpsdStream struct {
	net.Conn
	reader     *bufio.Reader
	device     string
	identity   os.FileInfo
	owned      *gpsdProcess
	stopShared func(net.Conn) error
}

func (s *gpsdStream) Read(b []byte) (int, error) { return s.reader.Read(b) }

// Only a foreground gpsd started by this connection has an owned process.
func (s *gpsdStream) Close() error {
	err := s.Conn.Close()
	s.owned.stop()
	return err
}

func (s *gpsdStream) stopPeer() error {
	if s.stopShared != nil {
		return s.stopShared(s.Conn)
	}
	return nil
}

type gpsdProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error // written before closing done
	once sync.Once
}

func (p *gpsdProcess) stop() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		select {
		case <-p.done:
			return
		default:
		}
		_ = p.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-p.done:
		case <-time.After(time.Second):
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	})
}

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
	port         string
	dial         func(context.Context, string, string) (net.Conn, error)
	claim        func(string) (io.Closer, error)
	launch       func(context.Context, string, Config) (*gpsdProcess, error)
	changeDevice func(context.Context, gpsdAction, string) error
	stat         func(string) (os.FileInfo, error)
	previous     gpsDeviceFile
	stopShared   func(net.Conn) error
}

type gpsDeviceFile struct {
	path    string
	info    os.FileInfo
	removed bool
}

func localGPSD() gpsdClient {
	dialer := &net.Dialer{Timeout: 500 * time.Millisecond}
	return gpsdClient{port: gpsdPort, dial: dialer.DialContext, claim: claimGPSDStart, launch: launchGPSD, changeDevice: changeGPSDDevice, stat: os.Stat, stopShared: stopSharedGPSD}
}

func claimGPSDStart(port string) (io.Closer, error) {
	if runtime.GOOS != "linux" {
		return nil, errors.New("此平台需先启动 gpsd；共享启动锁需要 Linux")
	}
	return net.ListenUnixgram("unixgram", &net.UnixAddr{Net: "unixgram", Name: "@ns3-gpsd-start-" + port})
}

func validateLocalGPSDevice(port string) error {
	if !strings.HasPrefix(port, "/dev/") || len(port) > 256 || strings.ContainsAny(port, "\x00\r\n") {
		return errors.New("GPS 串口路径无效")
	}
	path, err := filepath.EvalSymlinks(port)
	if err != nil {
		return fmt.Errorf("无法访问 %s，请刷新串口列表并选择当前 GPS：%w", port, err)
	}
	if !strings.HasPrefix(path, "/dev/") {
		return errors.New("GPS 串口必须位于 /dev 下")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		return fmt.Errorf("%s 不是字符设备", port)
	}
	return nil
}

func launchGPSD(ctx context.Context, port string, c Config) (*gpsdProcess, error) {
	if err := validateLocalGPSDevice(c.Port); err != nil {
		return nil, err
	}
	socket, err := privateGPSDSocket()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		return nil, fmt.Errorf("创建 gpsd 控制目录：%w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.Command("gpsd", "-N", "-F", socket, "-S", port, "-s", strconv.Itoa(c.BaudRate), "--", c.Port)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &gpsdProcess{cmd: cmd, done: make(chan struct{})}
	go func() { p.err = cmd.Wait(); close(p.done) }()
	return p, nil
}

func (g gpsdClient) connect(ctx context.Context, c Config, reserveDiscovered func(string) error) (*gpsdStream, error) {
	addr := net.JoinHostPort("127.0.0.1", g.port)
	var lock io.Closer
	defer func() {
		if lock != nil {
			lock.Close()
		}
	}()
	var process *gpsdProcess
	defer func() { process.stop() }()
	launched := false
	for {
		if process != nil {
			select {
			case <-process.done:
				if process.err != nil {
					return nil, fmt.Errorf("gpsd 启动后退出：%w", process.err)
				}
				return nil, errors.New("gpsd 启动后退出")
			default:
			}
		}
		conn, err := g.dial(ctx, "tcp", addr)
		if err == nil {
			stream, err := g.subscribe(ctx, conn, c.Port, reserveDiscovered)
			if err == nil {
				stream.owned = process
				if process == nil {
					stream.stopShared = g.stopShared
				}
				process = nil
			}
			return stream, err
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
			process, err = g.launch(ctx, g.port, c)
			if err != nil {
				return nil, fmt.Errorf("启动 gpsd (%s, %d baud): %w", c.Port, c.BaudRate, err)
			}
			launched = true
			g.previous = gpsDeviceFile{}
			continue
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("等待 gpsd %s 就绪: %w", addr, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (g gpsdClient) subscribe(ctx context.Context, conn net.Conn, preferredPort string, reserveDiscovered func(string) error) (*gpsdStream, error) {
	stopCancel := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopCancel()
	var err error
	stream := &gpsdStream{Conn: conn, reader: bufio.NewReaderSize(conn, 64*1024)}
	if err = conn.SetDeadline(time.Now().Add(2 * time.Second)); err == nil {
		err = g.watch(ctx, stream, preferredPort, reserveDiscovered)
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

func (s *gpsdStream) selectDevice(preferredPort string) error {
	if _, err := io.WriteString(s.Conn, "?DEVICES;\n"); err != nil {
		return err
	}
	devices, err := s.reply("DEVICES")
	if err != nil {
		return err
	}
	s.device = ""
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
	return nil
}

func (g gpsdClient) ensureDevice(ctx context.Context, s *gpsdStream, preferredPort string, reserveDiscovered func(string) error) error {
	err := s.selectDevice(preferredPort)
	if err == nil {
		if preferredPort == "" && s.device != "" {
			if err := reserveDiscovered(s.device); err != nil {
				return err
			}
		}
		if g.previous.info == nil || g.previous.path != s.device {
			return nil
		}
		info, err := g.stat(s.device)
		if err != nil {
			return fmt.Errorf("无法访问 %s，请刷新串口列表并选择当前 GPS：%w", s.device, err)
		}
		if !g.previous.removed && os.SameFile(g.previous.info, info) {
			return nil
		}
		// WATCH can succeed on a reused name while gpsd still reads the old
		// file descriptor. Reopen only the receiver known to have changed.
		preferredPort = s.device
		if err := g.changeDevice(ctx, gpsdRemove, preferredPort); err != nil && !errors.Is(err, errControlRejected) {
			return fmt.Errorf("重新打开已更换的 GPS %s：%w", preferredPort, err)
		}
	} else if !errors.Is(err, errGPSDeviceMissing) || preferredPort == virtualGPSPort() {
		return err
	}
	registerErr := g.changeDevice(ctx, gpsdAdd, preferredPort)
	if errors.Is(registerErr, os.ErrNotExist) {
		return registerErr
	}
	// udev can register the device concurrently, even when '+' reports
	// "already active" or this user cannot access the control socket.
	if err := s.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	until := time.Now().Add(time.Second)
	for {
		err = s.selectDevice(preferredPort)
		if !errors.Is(err, errGPSDeviceMissing) {
			return err
		}
		if time.Now().After(until) {
			if registerErr != nil {
				return fmt.Errorf("%w；%w", err, registerErr)
			}
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (g gpsdClient) watch(ctx context.Context, s *gpsdStream, preferredPort string, reserveDiscovered func(string) error) error {
	if _, err := s.reply("VERSION"); err != nil {
		return err
	}
	if err := g.ensureDevice(ctx, s, preferredPort, reserveDiscovered); err != nil {
		return err
	}
	if strings.HasPrefix(s.device, "/dev/") {
		info, err := g.stat(s.device)
		if err != nil {
			return fmt.Errorf("无法访问 %s，请刷新串口列表并选择当前 GPS：%w", s.device, err)
		}
		s.identity = info
	}
	if err := s.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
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
