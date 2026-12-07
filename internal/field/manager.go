package field

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.bug.st/serial"
)

type Config struct {
	Device         string `json:"device"`
	Port           string `json:"port"`
	BaudRate       int    `json:"baudRate"`
	DataBits       int    `json:"dataBits"`
	StopBits       int    `json:"stopBits"`
	Parity         string `json:"parity"`
	PollIntervalMS int    `json:"pollIntervalMs"`
}
type SyncResult struct {
	Source        string `json:"source"`
	SentAt        string `json:"sentAt"`
	TargetUTCTime string `json:"targetUtcTime"`
	State         string `json:"state"`
}
type DeviceState struct {
	TrueHeading                         *float64 `json:"trueHeading,omitempty"`
	CourseOverGround                    *float64 `json:"courseOverGround,omitempty"`
	headingReceived, courseReceived     time.Time
	Source                              string      `json:"source,omitempty"`
	Connected                           bool        `json:"connected"`
	Port                                string      `json:"port"`
	BaudRate                            int         `json:"baudRate"`
	DataBits                            int         `json:"dataBits"`
	StopBits                            int         `json:"stopBits"`
	Parity                              string      `json:"parity"`
	PollIntervalMS                      int         `json:"pollIntervalMs"`
	FixValid                            bool        `json:"fixValid"`
	FixQuality                          *int        `json:"fixQuality,omitempty"`
	Satellites                          *int        `json:"satellites,omitempty"`
	Latitude                            *float64    `json:"latitude,omitempty"`
	Longitude                           *float64    `json:"longitude,omitempty"`
	AltitudeM                           *float64    `json:"altitudeM,omitempty"`
	HDOP                                *float64    `json:"hdop,omitempty"`
	UTCTime                             string      `json:"utcTime,omitempty"`
	LastReceivedAt                      string      `json:"lastReceivedAt,omitempty"`
	TimeReceivedAt                      string      `json:"timeReceivedAt,omitempty"`
	Error                               string      `json:"error,omitempty"`
	Raw                                 string      `json:"raw,omitempty"`
	Stale                               bool        `json:"stale"`
	ValidTime                           bool        `json:"validTime"`
	LastSync                            *SyncResult `json:"lastSync,omitempty"`
	received, timeReceived, fixReceived time.Time
}
type Status struct {
	OK         bool                   `json:"ok"`
	SystemTime string                 `json:"systemTime"`
	GPS        DeviceState            `json:"gps"`
	Atomic     DeviceState            `json:"atomic"`
	Atomics    map[string]DeviceState `json:"atomics"`
	ClockTools ClockToolsState        `json:"clockTools"`
}
type Port interface {
	io.ReadWriteCloser
	SetReadTimeout(time.Duration) error
}
type session struct {
	commands *Commands // Optional immutable profile for this connection.
	port     io.ReadWriteCloser
	key      string
	config   Config
	done     chan struct{}
	once     sync.Once
	writeMu  sync.Mutex
}

func (s *session) close() { s.once.Do(func() { close(s.done); _ = s.port.Close() }) }
func (s *session) write(command string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	select {
	case <-s.done:
		return errors.New("串口已断开")
	default:
	}
	n, e := s.port.Write([]byte(command))
	if e == nil && n != len(command) {
		e = io.ErrShortWrite
	}
	return e
}

type Manager struct {
	demoGPS, demoClock string
	mu                 sync.Mutex
	syncMu             sync.Mutex
	commands           Commands
	nextAtomic         int
	closed             bool
	auto               AutoSyncState
	autoCancel         chan struct{}
	setClock           func(time.Time) error
	sessions           map[string]*session
	states             map[string]DeviceState
	gpsd               gpsdClient
	gpsCancel          context.CancelFunc
	gpsDone            chan struct{}
	gpsPortKey         string
	open               func(Config) (Port, error)
	now                func() time.Time
}

func NewManager() *Manager {
	return &Manager{sessions: map[string]*session{}, states: map[string]DeviceState{"gps": {}, "atomic": {}}, open: openPort, gpsd: localGPSD(), now: time.Now, commands: DefaultCommands(), setClock: setSystemClock}
}
func atomicDevice(s string) bool {
	if s == "atomic" {
		return true
	}
	if !strings.HasPrefix(s, "atomic:") {
		return false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(s, "atomic:"))
	return err == nil && n > 0 && n <= 1000000
}
func validDevice(s string) bool { return s == "gps" || atomicDevice(s) }
func validateConfig(c *Config) error {
	if !validDevice(c.Device) {
		return errors.New("device 必须为 gps 或 atomic")
	}
	c.Port = strings.TrimSpace(c.Port)
	if c.Port == "" || len(c.Port) > 256 || strings.ContainsAny(c.Port, "\x00\r\n") {
		return errors.New("串口路径无效")
	}
	if runtime.GOOS == "windows" {
		name := strings.ToUpper(strings.TrimPrefix(c.Port, `\\.\`))
		if !strings.HasPrefix(name, "COM") || len(name) < 4 {
			return errors.New("请选择 COM 串口")
		}
		for _, c := range name[3:] {
			if c < '0' || c > '9' {
				return errors.New("请选择 COM 串口")
			}
		}
	} else if !strings.HasPrefix(c.Port, "/dev/") {
		return errors.New("串口必须位于 /dev 下")
	}
	if c.BaudRate < 300 || c.BaudRate > 4000000 {
		return errors.New("波特率必须为 300–4000000")
	}
	if c.DataBits < 5 || c.DataBits > 8 {
		return errors.New("数据位必须为 5–8")
	}
	if c.StopBits != 1 && c.StopBits != 2 {
		return errors.New("停止位必须为 1 或 2")
	}
	if c.Parity != "none" && c.Parity != "even" && c.Parity != "odd" {
		return errors.New("校验必须为 none、even 或 odd")
	}
	if c.PollIntervalMS == 0 {
		c.PollIntervalMS = 1000
	}
	if c.PollIntervalMS < 200 || c.PollIntervalMS > 60000 {
		return errors.New("查询周期必须为 200–60000 ms")
	}
	return nil
}
func portKey(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(strings.TrimPrefix(name, `\\.\`))
	}
	if real, e := filepath.EvalSymlinks(name); e == nil {
		return real
	}
	return filepath.Clean(name)
}
func openPort(c Config) (Port, error) {
	parity := serial.NoParity
	if c.Parity == "even" {
		parity = serial.EvenParity
	} else if c.Parity == "odd" {
		parity = serial.OddParity
	}
	stop := serial.OneStopBit
	if c.StopBits == 2 {
		stop = serial.TwoStopBits
	}
	return serial.Open(c.Port, &serial.Mode{BaudRate: c.BaudRate, DataBits: c.DataBits, StopBits: stop, Parity: parity})
}
func (m *Manager) Connect(c Config) error {
	if (m.demoGPS != "" && c.Device == "gps" && c.Port == m.demoGPS) || (m.demoClock != "" && atomicDevice(c.Device) && c.Port == m.demoClock) {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.connectSerialLocked(c, nil, "virtual")
	}
	if c.Device == "gps" {
		return m.connectGPS(c)
	}
	return m.connect(c, nil)
}

func (m *Manager) connect(c Config, commands *Commands) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.connectSerialLocked(c, commands, "serial")
}
func (m *Manager) connectSerialLocked(c Config, commands *Commands, source string) error {
	if m.closed {
		return errors.New("服务正在退出")
	}
	if m.sessions[c.Device] != nil {
		return errors.New("设备已连接，请先断开再更换连接")
	}
	if err := validateConfig(&c); err != nil {
		return err
	}
	if atomicDevice(c.Device) {
		count := 0
		for id := range m.sessions {
			if atomicDevice(id) {
				count++
			}
		}
		if count >= 64 {
			return errors.New("最多连接 64 台原子钟")
		}
	}
	if m.portInUse(portKey(c.Port)) {
		return errors.New("串口已连接；请先断开，GPS 与原子钟不可共用同一串口")
	}
	p, e := m.open(c)
	if e != nil {
		return fmt.Errorf("打开串口失败: %w", e)
	}
	if e = p.SetReadTimeout(250 * time.Millisecond); e != nil {
		_ = p.Close()
		return fmt.Errorf("设置读取超时失败: %w", e)
	}
	state := DeviceState{Connected: true, Source: source, Port: c.Port, BaudRate: c.BaudRate, DataBits: c.DataBits, StopBits: c.StopBits, Parity: c.Parity, PollIntervalMS: c.PollIntervalMS}
	m.startSession(c, p, state, commands)
	return nil
}

func (m *Manager) connectGPS(c Config) error {
	c.Port = strings.TrimSpace(c.Port)
	m.mu.Lock()
	if m.closed || m.gpsDone != nil || m.sessions["gps"] != nil {
		m.mu.Unlock()
		return errors.New("服务正在退出或 GPS 已在连接")
	}
	// Reserve the selected launch port against concurrent clock connections.
	// Blank selection allows gpsd to supply its default receiver.
	if c.Port != "" {
		key := portKey(c.Port)
		if m.portInUse(key) {
			m.mu.Unlock()
			return errors.New("所选 GPS 串口已被占用")
		}
		m.gpsPortKey = key
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	m.gpsCancel = cancel
	m.gpsDone = make(chan struct{})
	gpsd := m.gpsd
	m.mu.Unlock()

	stream, err := gpsd.connect(ctx, c, m.reserveDiscoveredGPSPort)
	m.mu.Lock()
	defer m.mu.Unlock()
	defer cancel()
	close(m.gpsDone)
	m.gpsDone = nil
	m.gpsCancel = nil
	m.gpsPortKey = ""
	if errors.Is(err, errGPSDeviceMissing) && ctx.Err() == nil && c.Port != "" && c.Port == virtualGPSPort() {
		return m.connectSerialLocked(c, nil, "virtual")
	}
	if err != nil {
		return err
	}
	if ctx.Err() != nil || m.closed {
		stream.Close()
		return errors.New("GPS 连接已取消")
	}
	if stream.device != "" && m.portInUse(portKey(stream.device)) {
		stream.Close()
		return errors.New("gpsd 设备的串口已被占用")
	}
	c.Port = stream.device
	m.gpsd.previous = gpsDeviceFile{path: c.Port, info: stream.identity}
	m.startSession(c, stream, DeviceState{Connected: true, Source: "gpsd", Port: stream.device}, nil)
	if stream.identity != nil {
		go m.watchGPSPort(m.sessions["gps"], stream)
	}
	return nil
}

func (m *Manager) reserveDiscoveredGPSPort(port string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := portKey(port)
	if m.portInUse(key) {
		return errors.New("gpsd 设备的串口已被占用")
	}
	m.gpsPortKey = key
	return nil
}

// gpsd can keep the TCP subscription open after a USB receiver is unplugged.
// Compare the device inode as well as its path to catch fast same-name swaps.
var errGPSRemoved = errors.New("已拔出或更换")

func (m *Manager) watchGPSPort(s *session, stream *gpsdStream) {
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			info, err := m.gpsd.stat(stream.device)
			if errors.Is(err, os.ErrNotExist) || (err == nil && !os.SameFile(stream.identity, info)) {
				m.mu.Lock()
				if m.sessions["gps"] == s {
					m.gpsd.previous.removed = true
				}
				m.mu.Unlock()
				m.fail(s, fmt.Errorf("GPS 串口 %s %w，请选择当前串口并重新连接", stream.device, errGPSRemoved))
				return
			}
		}
	}
}

func (m *Manager) portInUse(key string) bool {
	if key != "" && key == m.gpsPortKey {
		return true
	}
	for _, s := range m.sessions {
		if s.key == key {
			return true
		}
	}
	return false
}

// Called with m.mu held.
func (m *Manager) startSession(c Config, port io.ReadWriteCloser, state DeviceState, commands *Commands) {
	s := &session{port: port, config: c, commands: commands, done: make(chan struct{})}
	if state.Port != "" {
		s.key = portKey(state.Port)
	}
	m.sessions[c.Device] = s
	m.states[c.Device] = state
	go m.read(s)
	if atomicDevice(c.Device) {
		go m.poll(s)
	}
}
func (m *Manager) Disconnect(device string) error {
	if !validDevice(device) {
		return errors.New("device 必须为 gps 或 atomic")
	}
	m.mu.Lock()
	var pending chan struct{}
	if device == "gps" && m.gpsCancel != nil {
		pending = m.gpsDone
		m.gpsCancel()
	}
	s := m.sessions[device]
	if m.auto.Enabled && m.auto.Device == device {
		m.auto.Error = "原子钟已断开，自动同步已关闭"
		m.stopAutoLocked()
	}
	var stopErr error
	if device == "gps" && s != nil {
		if stream, ok := s.port.(*gpsdStream); ok && !m.closed {
			if err := stream.stopPeer(); err != nil {
				stopErr = fmt.Errorf("已断开 GPS 订阅，结束共享 gpsd 失败：%w", err)
			}
		}
		s.close()
	}
	delete(m.sessions, device)
	state := m.states[device]
	if stopErr != nil {
		state.Error = bounded(stopErr.Error())
	}
	state.Connected = false
	state.FixValid = false
	state.ValidTime = false
	m.states[device] = state
	m.mu.Unlock()
	if s != nil {
		s.close()
	}
	if pending != nil {
		<-pending
	}
	return stopErr
}
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	gpsDone := m.gpsDone
	if m.gpsCancel != nil {
		m.gpsCancel()
	}
	m.stopAutoLocked()
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.Disconnect(id)
	}
	if gpsDone != nil {
		<-gpsDone
	}
	// Wait for an in-flight synchronization after closing ports to unblock writes.
	m.syncMu.Lock()
	m.syncMu.Unlock()
}
func (m *Manager) fail(s *session, e error) {
	m.mu.Lock()
	if m.sessions[s.config.Device] == s {
		if s.config.Device == "gps" {
			if stream, ok := s.port.(*gpsdStream); ok && errors.Is(e, errGPSRemoved) && !m.closed {
				if err := stream.stopPeer(); err != nil {
					e = fmt.Errorf("%w；结束共享 gpsd 失败：%v", e, err)
				}
			}
			s.close()
		}
		delete(m.sessions, s.config.Device)
		if m.auto.Enabled && m.auto.Device == s.config.Device {
			m.auto.Error = "串口连接失败，自动同步已关闭：" + bounded(e.Error())
			m.stopAutoLocked()
		}
		st := m.states[s.config.Device]
		st.Connected = false
		st.FixValid = false
		st.ValidTime = false
		st.Error = bounded(e.Error())
		m.states[s.config.Device] = st
	}
	m.mu.Unlock()
	s.close()
}
func bounded(s string) string {
	if len(s) > 512 {
		return s[:512]
	}
	return s
}
func (m *Manager) recordError(s *session, e error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[s.config.Device] != s {
		return
	}
	st := m.states[s.config.Device]
	st.Error = bounded(e.Error())
	m.states[s.config.Device] = st
}
func (m *Manager) read(s *session) {
	var framer Framer
	buf := make([]byte, 1024)
	for {
		select {
		case <-s.done:
			return
		default:
		}
		n, e := s.port.Read(buf)
		if e != nil {
			m.fail(s, fmt.Errorf("设备连接读取失败: %w", e))
			return
		}
		if n == 0 {
			continue
		}
		lines, overflow := framer.Feed(buf[:n])
		if overflow {
			m.recordError(s, errors.New("串口行超过 4096 字节，已丢弃"))
		}
		for _, line := range lines {
			m.consume(s, line)
		}
	}
}
func (m *Manager) consume(s *session, line string) {
	var update *GPSUpdate
	var at time.Time
	var err error
	if s.config.Device == "gps" {
		update, err = ParseGPS(line)
		if err == nil && update == nil {
			return
		}
	} else {
		at, err = ParseAtomic(line)
	}
	if err != nil {
		m.recordError(s, err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[s.config.Device] != s {
		return
	}
	st := m.states[s.config.Device]
	now := m.now()
	st.received = now
	st.LastReceivedAt = now.UTC().Format(time.RFC3339Nano)
	st.Error = ""
	st.Raw = bounded(line)
	if update != nil {
		switch update.Kind {
		case "HDT":
			st.TrueHeading, st.headingReceived = update.TrueHeading, now
		case "VTG", "RMC":
			st.CourseOverGround, st.courseReceived = update.CourseOverGround, now
		}
		if update.FixValid != nil {
			st.FixValid = *update.FixValid
			st.fixReceived = now
			if !st.FixValid {
				st.TrueHeading, st.CourseOverGround = nil, nil
				st.Latitude = nil
				st.Longitude = nil
			}
		}
		if update.Latitude != nil {
			st.Latitude = update.Latitude
			st.Longitude = update.Longitude
		}
		if update.FixQuality != nil {
			st.FixQuality = update.FixQuality
		}
		if update.Satellites != nil {
			st.Satellites = update.Satellites
		}
		if update.AltitudeM != nil {
			st.AltitudeM = update.AltitudeM
		}
		if update.HDOP != nil {
			st.HDOP = update.HDOP
		}
		if update.TimeValid != nil {
			st.ValidTime = *update.TimeValid
		}
		if update.Time != nil {
			at = *update.Time
		}
	}
	if !at.IsZero() {
		st.UTCTime = at.UTC().Format(time.RFC3339Nano)
		st.TimeReceivedAt = st.LastReceivedAt
		st.timeReceived = now
		st.ValidTime = true
	}
	m.states[s.config.Device] = st
}
func (m *Manager) poll(s *session) {
	ticker := time.NewTicker(time.Duration(s.config.PollIntervalMS) * time.Millisecond)
	defer ticker.Stop()
	for {
		m.mu.Lock()
		commands := m.commands
		if s.commands != nil {
			commands = *s.commands
		}
		m.mu.Unlock()
		if e := s.write(commands.Query + commands.ending()); e != nil {
			m.fail(s, fmt.Errorf("原子钟查询失败: %w", e))
			return
		}
		select {
		case <-s.done:
			return
		case <-ticker.C:
		}
	}
}
func (m *Manager) state(device string, now time.Time) DeviceState {
	st := m.states[device]
	maxAge := 5 * time.Second
	if atomicDevice(device) && time.Duration(st.PollIntervalMS)*3*time.Millisecond > maxAge {
		maxAge = time.Duration(st.PollIntervalMS) * 3 * time.Millisecond
	}
	st.Stale = !st.Connected || st.received.IsZero() || now.Sub(st.received) > maxAge
	st.ValidTime = st.ValidTime && st.Connected && !st.timeReceived.IsZero() && now.Sub(st.timeReceived) <= maxAge
	st.FixValid = st.FixValid && st.Connected && !st.fixReceived.IsZero() && now.Sub(st.fixReceived) <= maxAge
	if !st.FixValid || now.Sub(st.headingReceived) > maxAge {
		st.TrueHeading = nil
	}
	if !st.FixValid || now.Sub(st.courseReceived) > maxAge {
		st.CourseOverGround = nil
	}
	return st
}

type GPSPosition struct {
	Latitude   float64   `json:"latitude"`
	Longitude  float64   `json:"longitude"`
	ReceivedAt time.Time `json:"receivedAt"`
}

func (m *Manager) CurrentPosition() *GPSPosition {
	m.mu.Lock()
	defer m.mu.Unlock()
	gps := m.state("gps", m.now())
	if !gps.Connected || gps.Stale || !gps.FixValid || gps.Error != "" || gps.Latitude == nil || gps.Longitude == nil {
		return nil
	}
	return &GPSPosition{Latitude: *gps.Latitude, Longitude: *gps.Longitude, ReceivedAt: gps.fixReceived.UTC()}
}

func (m *Manager) Snapshot() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	atomics := map[string]DeviceState{}
	for id := range m.states {
		if atomicDevice(id) {
			atomics[id] = m.state(id, now)
		}
	}
	return Status{OK: true, SystemTime: now.UTC().Format(time.RFC3339Nano), GPS: m.state("gps", now), Atomic: m.state("atomic", now), Atomics: atomics, ClockTools: ClockToolsState{Commands: m.commands, Auto: m.auto}}
}
func (m *Manager) SyncAtomic(source string) (SyncResult, error) {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	m.mu.Lock()
	if m.auto.Enabled {
		m.mu.Unlock()
		return SyncResult{}, errors.New("请先关闭自动同步，再执行手动校时")
	}
	s := m.sessions["atomic"]
	now := m.now()
	target := now
	if s == nil {
		m.mu.Unlock()
		return SyncResult{}, errors.New("请先连接原子钟")
	}
	if source == "gps" {
		gps := m.state("gps", now)
		if !gps.ValidTime {
			m.mu.Unlock()
			return SyncResult{}, errors.New("GPS UTC 时间无效或已过期")
		}
		parsed, e := time.Parse(time.RFC3339Nano, gps.UTCTime)
		if e != nil {
			m.mu.Unlock()
			return SyncResult{}, e
		}
		target = parsed.Add(now.Sub(gps.timeReceived))
	} else if source != "system" {
		m.mu.Unlock()
		return SyncResult{}, errors.New("source 必须为 gps 或 system")
	}
	commands := m.commands
	m.mu.Unlock()
	command, err := commands.render(target)
	if err != nil {
		return SyncResult{}, err
	}
	if e := s.write(command); e != nil {
		m.fail(s, e)
		return SyncResult{}, e
	}
	result := SyncResult{Source: source, SentAt: now.UTC().Format(time.RFC3339Nano), TargetUTCTime: time.Unix(target.Unix(), 0).UTC().Format(time.RFC3339), State: "sent"}
	m.mu.Lock()
	if m.sessions["atomic"] == s {
		st := m.states["atomic"]
		st.LastSync = &result
		m.states["atomic"] = st
	}
	m.mu.Unlock()
	return result, nil
}
