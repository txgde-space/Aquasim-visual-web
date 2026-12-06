// Package serialdebug provides byte transport for the field serial terminal.
// The lifetime of an open device is bounded by its HTTP receive stream.
package serialdebug

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.bug.st/serial"
)

type config struct {
	Port                         string
	BaudRate, DataBits, StopBits int
	Parity                       string
}
type session struct {
	port     io.ReadWriteCloser
	writeMu  sync.Mutex
	released chan struct{}
}

func (sess *session) closePort() {
	sess.writeMu.Lock()
	defer sess.writeMu.Unlock()
	if sess.port != nil {
		sess.port.Close()
		sess.port = nil
	}
}

type service struct {
	ctx      context.Context
	mu       sync.Mutex
	sessions map[string]*session
	devices  map[string]bool
}

var comName = regexp.MustCompile(`(?i)^COM[1-9][0-9]*$`)
var ttyName = regexp.MustCompile(`^/dev/(tty(USB|ACM|S|AMA|THS|AP|XRUSB|GS)[0-9]+|pts/[0-9]+|(cu|tty)\.[^/]+|rfcomm[0-9]+)$`)

func (c config) settings() (string, *serial.Mode, error) {
	if c.BaudRate < 300 || c.BaudRate > 4000000 || c.DataBits < 5 || c.DataBits > 8 || (c.StopBits != 1 && c.StopBits != 2) {
		return "", nil, errors.New("串口参数无效")
	}
	parity, ok := map[string]serial.Parity{"none": serial.NoParity, "even": serial.EvenParity, "odd": serial.OddParity}[c.Parity]
	if !ok {
		return "", nil, errors.New("校验位无效")
	}
	mode := &serial.Mode{BaudRate: c.BaudRate, DataBits: c.DataBits, Parity: parity, StopBits: serial.OneStopBit}
	if c.StopBits == 2 {
		mode.StopBits = serial.TwoStopBits
	}
	if runtime.GOOS == "windows" {
		if !comName.MatchString(c.Port) {
			return "", nil, errors.New("请选择 COM 串口")
		}
		return strings.ToUpper(c.Port), mode, nil
	}
	name, err := filepath.EvalSymlinks(c.Port)
	if err != nil {
		return "", nil, err
	}
	if !ttyName.MatchString(name) {
		return "", nil, errors.New("请选择串口或 /dev/pts 下的虚拟串口")
	}
	info, err := os.Stat(name)
	if err != nil {
		return "", nil, err
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		return "", nil, errors.New("该路径不是串口设备")
	}
	return name, mode, nil
}

func Handler(ctx context.Context) http.Handler {
	s := &service{ctx: ctx, sessions: make(map[string]*session), devices: make(map[string]bool)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/serial-debug/ports", func(w http.ResponseWriter, r *http.Request) {
		list, err := serial.GetPortsList()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if list == nil {
			list = []string{}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(list)
	})
	mux.HandleFunc("POST /api/serial-debug/connect", s.connect)
	mux.HandleFunc("POST /api/serial-debug/write", s.write)
	mux.HandleFunc("POST /api/serial-debug/disconnect", s.disconnect)
	return mux
}

func (s *service) connect(w http.ResponseWriter, r *http.Request) {
	var c config
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		http.Error(w, "串口配置无效", 400)
		return
	}
	name, mode, err := c.settings()
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	s.mu.Lock()
	if s.devices[name] {
		s.mu.Unlock()
		http.Error(w, "串口正在使用", 409)
		return
	}
	s.devices[name] = true
	s.mu.Unlock()
	id := rand.Text()
	released := make(chan struct{})
	defer close(released)
	defer func() { s.mu.Lock(); delete(s.devices, name); delete(s.sessions, id); s.mu.Unlock() }()
	port, err := serial.Open(name, mode)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	sess := &session{port: port, released: released}
	defer sess.closePort()
	stopRequest := context.AfterFunc(r.Context(), sess.closePort)
	defer stopRequest()
	stopServer := context.AfterFunc(s.ctx, sess.closePort)
	defer stopServer()
	s.mu.Lock()
	s.sessions[id] = sess
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	enc := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	send := func(item any) bool {
		controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
		err := enc.Encode(item)
		if err == nil {
			err = controller.Flush()
		}
		controller.SetWriteDeadline(time.Time{})
		return err == nil
	}
	if !send(map[string]string{"session": id}) {
		return
	}
	buf := make([]byte, 4096)
	for {
		n, e := port.Read(buf)
		if n > 0 && !send(map[string][]byte{"data": buf[:n]}) {
			return
		}
		if e != nil {
			send(map[string]string{"error": e.Error()})
			return
		}
	}
}

func (s *service) disconnect(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	sess := s.sessions[r.Header.Get("X-Serial-Session")]
	s.mu.Unlock()
	if sess != nil {
		sess.closePort()
		select {
		case <-sess.released:
		case <-r.Context().Done():
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

var charsets = map[string]encoding.Encoding{
	"gb18030": simplifiedchinese.GB18030, "big5": traditionalchinese.Big5, "shift_jis": japanese.ShiftJIS,
	"utf-16le": unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM),
}

func encodeText(src []byte, charset, ending string) ([]byte, error) {
	if !utf8.Valid(src) {
		return nil, errors.New("待发送文本不是有效的 UTF-8")
	}
	suffix, ok := map[string]string{"none": "", "CR": "\r", "LF": "\n", "CRLF": "\r\n"}[ending]
	if !ok {
		return nil, errors.New("行尾无效")
	}
	switch charset {
	case "utf-8":
	case "ascii":
		if bytes.IndexFunc(src, func(r rune) bool { return r > 127 }) >= 0 {
			return nil, errors.New("发送内容含非 ASCII 字符")
		}
	default:
		codec := charsets[charset]
		if codec == nil {
			return nil, errors.New("不支持的字符编码")
		}
		var err error
		src, err = codec.NewEncoder().Bytes(src)
		if err != nil {
			return nil, fmt.Errorf("文本无法使用 %s 编码：%w", charset, err)
		}
	}
	if len(src)+len(suffix) > 65536 {
		return nil, errors.New("单次发送最多 65536 字节")
	}
	return append(src, suffix...), nil
}

func (s *service) write(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	sess := s.sessions[r.Header.Get("X-Serial-Session")]
	s.mu.Unlock()
	if sess == nil {
		http.Error(w, "串口连接已关闭", 409)
		return
	}
	charset := r.Header.Get("X-Serial-Encoding")
	limit := int64(65536)
	if charset != "" {
		limit *= 4
	} // The wire limit applies after transcoding.
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil || len(data) == 0 {
		http.Error(w, "发送长度必须在 1–65536 字节之间", 400)
		return
	}
	if charset != "" {
		data, err = encodeText(data, charset, r.Header.Get("X-Serial-Ending"))
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}
	sess.writeMu.Lock()
	if sess.port == nil {
		sess.writeMu.Unlock()
		http.Error(w, "串口连接已关闭", 409)
		return
	}
	n, err := sess.port.Write(data)
	sess.writeMu.Unlock()
	if err != nil || n != len(data) {
		http.Error(w, fmt.Sprintf("串口写入 %d/%d 字节：%v", n, len(data), err), 502)
		return
	}
	if charset != "" {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(data)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
