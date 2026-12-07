// Package fieldtrials serves local experiment configurations and modem observation journals.
package fieldtrials

import (
	"bufio"

	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"aquasim-standalone/internal/field"
)

//go:embed swarm-five.json
var builtin []byte

var validID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,80}$")

const LibraryDirectory = "experiments"

const prefix = "/api/field/trials/"

// Defer creating the field library until a field request actually needs it.
type TrialHandler struct {
	http.Handler
	jobs sync.WaitGroup
}

func (h *TrialHandler) Wait() { h.jobs.Wait() }

func Handler(ctx context.Context, dir, library string, currentPosition func() *field.GPSPosition, projects ...string) *TrialHandler {
	h := &TrialHandler{}
	init := sync.OnceValues(func() (*Service, error) {
		if dir == "" {
			base, err := os.UserConfigDir()
			if err != nil {
				return nil, err
			}
			dir = filepath.Join(base, "aquasim", "field")
		}
		svc, err := newService(ctx, dir, library)
		if err == nil {
			svc.jobs = &h.jobs
			svc.projects = projects
			svc.currentPosition = currentPosition
		}
		return svc, err
	})
	h.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		service, err := init()
		if err != nil {
			field.JSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		service.ServeHTTP(w, r)
	})
	return h
}

type Service struct {
	currentPosition func() *field.GPSPosition
	dir             string
	library         string
	projects        []string
	projectMu       sync.Mutex
	profileMu       sync.Mutex
	runMu           sync.Mutex
	active          map[string]*launch
	jobs            *sync.WaitGroup
	ctx             context.Context
}

func New(ctx context.Context, dir string) (*Service, error) {
	return newService(ctx, dir, filepath.Join(dir, LibraryDirectory))
}

func newService(ctx context.Context, dir, library string) (*Service, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	for _, sub := range []string{"profiles", "runs"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0700); err != nil {
			return nil, err
		}
	}
	return &Service{dir: root, library: library, ctx: ctx, active: make(map[string]*launch), jobs: new(sync.WaitGroup)}, nil
}
func id() string {
	var b [12]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
func save(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".write-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type settings struct {
	Group      string   `json:"runId"`
	Name       string   `json:"name"`
	Adapter    string   `json:"adapter"`
	Script     string   `json:"launchScript"`
	NS3Root    *string  `json:"ns3Root"`
	WorkingDir string   `json:"workingDirectory"` // Legacy profile field.
	Args       []string `json:"launchArgs"`
	Parameters []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"parameters"`
}
type profile struct {
	Trial settings `json:"fieldTrial"`
}
type entry struct {
	Folder string `json:"folder,omitempty"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Script string `json:"script,omitempty"`
}
type run struct {
	LocalAdapter bool               `json:"localAdapter,omitempty"`
	Group        string             `json:"runId,omitempty"`
	Finished     int64              `json:"finished,omitempty"`
	StartGPS     *field.GPSPosition `json:"startGPS,omitempty"`
	ID           string             `json:"id"`
	Profile      string             `json:"profile"`
	Name         string             `json:"name"`
	Adapter      string             `json:"adapter"`
	Created      int64              `json:"created"`
	Log          string             `json:"log"`
	Command      []string           `json:"command"`
	WorkingDir   string             `json:"workingDirectory,omitempty"`
	State        string             `json:"state,omitempty"`
	Detail       string             `json:"detail,omitempty"`
}
type requestError struct {
	status int
	text   string
}

func (e requestError) Error() string { return e.text }
func bad(msg string) error           { return requestError{400, msg} }
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	err := s.handle(w, r)
	if err == nil {
		return
	}
	code := 500
	var req requestError
	if errors.As(err, &req) {
		code = req.status
	} else if errors.Is(err, os.ErrNotExist) {
		code = 404
	}
	field.JSON(w, code, map[string]string{"error": err.Error()})
}
func (s *Service) handle(w http.ResponseWriter, r *http.Request) error {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, prefix), "/")
	if len(parts) > 1 && !validID.MatchString(parts[1]) {
		return bad("试验编号无效")
	}
	switch parts[0] {
	case "directories":
		if len(parts) == 1 {
			return s.directories(w, r)
		}
	case "files":
		if len(parts) == 1 {
			return s.projectFiles(w, r)
		}
	case "adapters":
		if len(parts) == 2 {
			return s.editAdapter(w, r, parts[1])
		}
		if len(parts) == 1 && r.Method == "GET" {
			if r.URL.Query().Get("draft") == "1" {
				field.JSON(w, 200, adapters)
				return nil
			}
			dir, err := s.profileDir(r.URL.Query().Get("profile"))
			if err != nil {
				return err
			}
			items, err := adapterList(dir)
			if err != nil {
				return err
			}
			field.JSON(w, 200, items)
			return nil
		}
	case "profiles":
		return s.profiles(w, r, parts)
	case "runs":
		dir := filepath.Join(s.dir, "runs")
		if len(parts) == 1 && r.Method == "GET" {
			dirs, err := os.ReadDir(dir)
			if err != nil {
				return err
			}
			out := []run{}
			for _, d := range dirs {
				if !d.IsDir() {
					continue
				}
				info, _, err := s.readRun(filepath.Join(dir, d.Name()))
				if err != nil {
					continue
				}
				if r.URL.Query().Get("all") == "1" || info.Profile == r.URL.Query().Get("profile") {
					out = append(out, info)
				}
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
			field.JSON(w, 200, out)
			return nil
		}
		if len(parts) == 1 && r.Method == "POST" {
			var body struct {
				Profile  string
				Start    bool
				Document json.RawMessage
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || !validID.MatchString(body.Profile) {
				return bad("请先保存试验配置")
			}
			source, err := s.profileSource(body.Profile)
			if err != nil {
				return err
			}
			data, err := source.read()
			if err != nil {
				return err
			}
			// Use this client's exact draft for this run even if another browser saves the profile concurrently.
			if len(body.Document) > 0 {
				data = body.Document
			}
			var p profile
			if err = json.Unmarshal(data, &p); err != nil {
				return err
			}
			cfg := p.Trial
			if strings.TrimSpace(cfg.Name) == "" {
				return bad("请填写试验名称")
			}
			if cfg.Adapter == "" {
				cfg.Adapter = "raw"
			}
			trialDir := filepath.Join(s.library, source.folder)
			decoderSource, err := adapterSource(trialDir, cfg.Adapter)
			if err != nil {
				return err
			}
			command, err := launchCommand(cfg)
			if err != nil {
				return err
			}
			if body.Start {
				command[0], err = libraryScript(trialDir, command[0])
				if err != nil {
					return err
				}
			} else if (source.folder != "" || source.script != "") && !filepath.IsAbs(command[0]) {
				command[0] = filepath.Join(trialDir, command[0])
			}
			if cfg.Group != "" && !validID.MatchString(cfg.Group) {
				return bad("场次标识仅支持 1–80 位字母、数字、横线和下划线")
			}
			info := run{LocalAdapter: decoderSource != nil, ID: id(), Group: cfg.Group, Name: cfg.Name, Profile: body.Profile, Adapter: cfg.Adapter, Command: command, Created: time.Now().UnixMilli()}
			if body.Start {
				info.WorkingDir, err = cfg.resolveRoot(trialDir)
				if err != nil {
					return err
				}
			}
			rd := filepath.Join(dir, info.ID)
			if err = os.Mkdir(rd, 0700); err != nil {
				return err
			}
			info.Log = filepath.Join(rd, "frames.jsonl")
			if body.Start {
				info.State = "running"
				if s.currentPosition != nil {
					info.StartGPS = s.currentPosition()
				}
			}
			if info.LocalAdapter {
				if err = save(filepath.Join(rd, adapterSnapshot), decoderSource); err != nil {
					os.RemoveAll(rd)
					return err
				}
			}
			if err = save(filepath.Join(rd, "profile.json"), data); err != nil {
				os.RemoveAll(rd)
				return err
			}

			if body.Start {
				err = s.startRun(info, rd)
			} else {
				err = writeRun(rd, info)
			}
			if err != nil {
				os.RemoveAll(rd)
				return err
			}
			field.JSON(w, 201, info)
			return nil
		}
		if len(parts) == 3 && parts[2] == "stop" && r.Method == "POST" {
			info, err := s.stopRun(r.Context(), filepath.Join(dir, parts[1]))
			if err != nil {
				return err
			}
			field.JSON(w, http.StatusOK, info)
			return nil
		}
		if len(parts) == 3 && parts[2] == "profile" && r.Method == "GET" {
			data, err := os.ReadFile(filepath.Join(dir, parts[1], "profile.json"))
			if err != nil {
				return err
			}
			field.JSON(w, 200, json.RawMessage(data))
			return nil
		}
		if len(parts) == 3 && parts[2] == "replay" && r.Method == "GET" {
			return s.replay(w, filepath.Join(dir, parts[1]))
		}
		if len(parts) == 3 && parts[2] == "journal" && (r.Method == "GET" || r.Method == "HEAD") {
			path, err := journalPath(filepath.Join(dir, parts[1]))
			if err != nil {
				return err
			}
			return downloadJournal(w, r, path, parts[1])
		}
		if len(parts) == 3 && parts[2] == "stream" && r.Method == "GET" {
			return s.stream(w, r, filepath.Join(dir, parts[1]))
		}
		if len(parts) == 3 && parts[2] == "output" && r.Method == "GET" {
			return s.launchOutput(w, r, filepath.Join(dir, parts[1]))
		}
	}
	return requestError{404, "未知试验接口"}
}

var variable = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func launchCommand(cfg settings) ([]string, error) {
	if strings.TrimSpace(cfg.Script) == "" {
		return nil, bad("请先配置启动脚本")
	}
	values := map[string]string{}
	for _, p := range cfg.Parameters {
		if _, ok := values[p.Key]; ok {
			return nil, bad("启动参数重名")
		}
		values[p.Key] = p.Value
	}
	out := []string{cfg.Script}
	for _, arg := range cfg.Args {
		missing := ""
		v := variable.ReplaceAllStringFunc(arg, func(k string) string {
			key := k[2 : len(k)-1]
			v, ok := values[key]
			if !ok {
				missing = key
			}
			return v
		})
		if missing != "" {
			return nil, bad("未定义启动参数 " + missing)
		}
		out = append(out, v)
	}
	return out, nil
}

type frame struct {
	CaptureLost int    `json:"captureLost,omitempty"`
	At          int64  `json:"at"`
	Node        int    `json:"node"`
	Direction   string `json:"direction"`
	Result      string `json:"result"`
	Stage       string `json:"stage,omitempty"`
	NextHop     uint16 `json:"nextHop,omitempty"`
	Hex         string `json:"hex"`
}
type event struct {
	frame
	Size    int      `json:"size"`
	Decoded *decoded `json:"decoded,omitempty"`
	Issue   string   `json:"issue,omitempty"`
}

func interpret(line []byte, a adapter) (event, error) {
	var e event
	if err := json.Unmarshal(line, &e.frame); err != nil {
		return e, err
	}
	if e.At <= 0 || e.At > 8640000000000000 || e.Result == "" || e.Node < 1 || e.Node > 65535 || (e.Direction != "rx" && e.Direction != "tx") {
		return e, errors.New("无效的节点收发记录")
	}
	data, err := hex.DecodeString(e.Hex)
	if err != nil {
		return e, err
	}
	e.Size = len(data)
	if a.decode != nil && e.Result == "ok" {
		d, err := a.decode(data)
		if err != nil {
			e.Issue = err.Error()
		} else {
			e.Decoded = d
		}
	}
	return e, nil
}

// A download taken during a serial write ends at the last complete JSON line.
func downloadJournal(w http.ResponseWriter, r *http.Request, path, runID string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	size, err := completeLines(file, info.Size())
	if err != nil {
		return err
	}
	if name := filepath.Base(path); nodeFilename.MatchString(name) {
		if size == 0 {
			return bad("节点日志正在初始化")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == "HEAD" {
			return nil
		}
		finished := hasNodeFooter(file, size)
		if _, err = io.CopyN(w, file, size); err != nil {
			return err
		}
		if !finished {
			_, err = io.WriteString(w, "]}\n")
		}
		return err
	}
	name := "field-" + runID + ".jsonl"
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, name, info.ModTime(), io.NewSectionReader(file, 0, size))
	return nil
}

func (s *Service) stream(w http.ResponseWriter, r *http.Request, dir string) error {
	info, finished, err := s.readRun(dir)
	if err != nil {
		return err
	}
	a, err := runAdapter(dir, info)
	if err != nil {
		return err
	}
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	var reader *bufio.Reader
	var nodeFile bool
	var offset int64
	if start := r.Header.Get("Last-Event-ID"); start != "" {
		offset, err = strconv.ParseInt(start, 10, 64)
		if err != nil || offset < 0 {
			return bad("日志游标无效")
		}
	}
	openJournal := func() error {
		path, err := journalPath(dir)
		if err != nil {
			return err
		}
		f, err = os.Open(path)
		if errors.Is(err, os.ErrNotExist) && offset == 0 {
			return nil
		}
		if err != nil {
			return err
		}
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if offset > st.Size() {
			return bad("日志游标无效")
		}
		if _, err = f.Seek(offset, 0); err != nil {
			return err
		}
		reader = bufio.NewReaderSize(f, 256*1024)
		nodeFile = nodeFilename.MatchString(filepath.Base(path))
		return nil
	}
	if err = openJournal(); err != nil {
		return err
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		return errors.New("不支持流式响应")
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	sendLaunch := func(info run) {
		if info.State != "" {
			data, _ := json.Marshal(info)
			fmt.Fprintf(w, "event: launch\ndata: %s\n\n", data)
		}
	}
	sendLaunch(info)
	fmt.Fprintf(w, "event: clock\ndata: %d\n\n", time.Now().UnixMilli())
	flusher.Flush()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var partial []byte
	var skipped bool
	beats := 0
	for {
		select {
		case <-s.ctx.Done():
			return nil
		case <-r.Context().Done():
			return nil
		default:
		}
		var fragment []byte
		readErr := io.EOF
		if reader == nil {
			if err = openJournal(); err != nil {
				return err
			}
		}
		if reader != nil {
			fragment, readErr = reader.ReadSlice('\n')
		}
		offset += int64(len(fragment))
		if len(partial)+len(fragment) > 240*1024 {
			skipped = true
		}
		if !skipped {
			partial = append(partial, fragment...)
		}
		if readErr == bufio.ErrBufferFull {
			continue
		}
		if readErr == nil {
			var payload []byte
			kind := "frame"
			line, frame := observationLine(partial, nodeFile)
			if !skipped && !frame {
				partial = partial[:0]
				continue
			}
			ev, parseErr := interpret(line, a)
			if parseErr != nil || skipped {
				kind = "invalid"
				payload = []byte(`"无效或过长的节点日志行"`)
			} else {
				payload, _ = json.Marshal(ev)
			}
			partial = partial[:0]
			skipped = false
			if _, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", offset, kind, payload); err != nil {
				return nil
			}
			flusher.Flush()
			continue
		}
		if readErr != io.EOF {
			return nil
		}
		select {
		case <-s.ctx.Done():
			return nil
		case <-r.Context().Done():
			return nil
		case <-finished:
			finished = nil
			latest, _, err := s.readRun(dir)
			if err != nil {
				return err
			}
			sendLaunch(latest)
			flusher.Flush()
		case <-ticker.C:
		}
		beats++
		if beats%40 == 0 {
			if _, err = fmt.Fprintf(w, "event: clock\ndata: %d\n\n", time.Now().UnixMilli()); err != nil {
				return nil
			}
			flusher.Flush()
		}
	}
}
