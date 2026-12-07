//go:build !wasip1

package decoder

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

const WorkerArg = "__adapter_worker"
const memoryPages = 128 << 4 // 128 MiB, in 64 KiB WebAssembly pages.

//go:generate sh generate.sh
//go:embed guest.wasm.gz
var guest []byte

// Serve runs only in the helper process. WASI has no preopened directories,
// network, environment, or application device handles.
func Serve(cacheDir string) error {
	r, err := gzip.NewReader(bytes.NewReader(guest))
	if err != nil {
		return err
	}
	defer r.Close()
	code, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	ctx := context.Background()
	cache, err := wazero.NewCompilationCacheWithDir(cacheDir)
	if err != nil {
		return err
	}
	defer cache.Close(ctx)
	rt := guestRuntime(ctx, cache)
	defer rt.Close(ctx)
	if _, err = wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		return err
	}
	_, err = rt.InstantiateWithConfig(ctx, code, wazero.NewModuleConfig().WithStdin(os.Stdin).WithStdout(os.Stdout).WithSysWalltime().WithSysNanotime().WithRandSource(rand.Reader))
	return err
}

func guestRuntime(ctx context.Context, cache wazero.CompilationCache) wazero.Runtime {
	return wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithMemoryLimitPages(memoryPages).WithCompilationCache(cache))
}

type worker struct {
	mu         sync.Mutex
	available  chan struct{}
	cmd        *exec.Cmd
	in         io.WriteCloser
	out        *bufio.Reader
	id, source string
	lastUse    time.Time
	idle       *time.Timer
}

// Only active workers consume memory. Queue capacity bounds callers waiting
// behind a slow decoder, across previews, saves, streams and exports.
type Pool struct {
	executable func() (string, error)
	workers    [2]worker
	admitted   chan struct{}
	cacheMu    sync.Mutex
	cacheDir   string
	closed     bool
}

func NewPool(executable func() (string, error)) *Pool {
	p := &Pool{executable: executable, admitted: make(chan struct{}, 8)}
	for i := range p.workers {
		p.workers[i].available = make(chan struct{}, 1)
		p.workers[i].release()
	}
	return p
}

// Reuse the primary worker for sequential frames. A second process only
// starts when the primary worker is already handling a request.
func (p *Pool) acquire() *worker {
	a, b := &p.workers[0], &p.workers[1]
	select {
	case <-a.available:
		return a
	default:
	}
	select {
	case <-a.available:
		return a
	case <-b.available:
		return b
	}
}

func (w *worker) release() { w.available <- struct{}{} }

// This cache holds only the embedded WASM interpreter's compiled machine
// code. It is private to the service and inaccessible to adapter scripts.
func (p *Pool) compilationDir() (string, error) {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	if p.closed {
		return "", errors.New("解码服务已关闭")
	}
	var err error
	if p.cacheDir == "" {
		p.cacheDir, err = os.MkdirTemp("", "aquasim-decoder-")
	}
	return p.cacheDir, err
}

func (p *Pool) Call(id, source string, frame []byte, check bool) (json.RawMessage, error) {
	if source == "" || len(source) > MaxSource {
		return nil, errors.New("适配器源码为空或过大")
	}
	select {
	case p.admitted <- struct{}{}:
		defer func() { <-p.admitted }()
	default:
		return nil, errors.New("解码队列已满，请稍后重试")
	}
	w := p.acquire()
	defer w.release()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cmd == nil {
		exe, err := p.executable()
		if err != nil {
			return nil, err
		}
		dir, err := p.compilationDir()
		if err != nil {
			return nil, err
		}
		if err := w.start(exe, dir); err != nil {
			return nil, fmt.Errorf("启动解码进程失败：%w", err)
		}
	}
	req := Request{ID: id, Frame: frame, Check: check}
	if w.id != id || w.source != source {
		req.Source = source
	}
	var reply Reply
	err := w.deadline(100*time.Millisecond, func() error {
		return w.exchange(req, &reply)
	})
	if err != nil {
		w.stop()
		return nil, fmt.Errorf("解码进程超时或达到资源限制：%w", err)
	}
	w.id, w.source = id, source
	w.lastUse = time.Now()
	if w.idle == nil {
		w.idle = time.AfterFunc(time.Minute, func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			if time.Since(w.lastUse) >= time.Minute {
				w.stop()
			}
		})
	} else {
		w.idle.Reset(time.Minute)
	}
	if reply.Error != "" {
		w.id, w.source = "", ""
		return nil, errors.New(reply.Error)
	}
	return reply.Value, nil
}

func (w *worker) exchange(req Request, reply *Reply) error {
	if err := json.NewEncoder(w.in).Encode(req); err != nil {
		return err
	}
	line, err := w.out.ReadSlice('\n')
	if err != nil {
		return err
	}
	return json.Unmarshal(line, reply)
}

func (w *worker) start(exe, cacheDir string) error {
	cmd := exec.Command(exe, WorkerArg, cacheDir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return err
	}
	w.cmd, w.in, w.out = cmd, stdin, bufio.NewReaderSize(stdout, MaxResult*2+8192)
	// Warm the entire request/response path using only a built-in frame.
	err = w.deadline(2*time.Minute, func() error {
		req := Request{ID: "warmup", Frame: []byte{1}, Source: "function decode(b){return {sender:b[0],kind:'ready'}}"}
		var reply Reply
		if err := w.exchange(req, &reply); err != nil {
			return err
		}
		if string(reply.Value) != `{"sender":1,"kind":"ready"}` {
			return errors.New("解码进程握手失败")
		}
		return nil
	})
	if err != nil {
		w.stop()
	}
	return err
}

// The parent enforces wall time even when the guest never returns to its VM.
func (w *worker) deadline(d time.Duration, fn func() error) error {
	process := w.cmd.Process
	done := make(chan struct{})
	timer := time.AfterFunc(d, func() { _ = process.Kill(); close(done) })
	err := fn()
	if !timer.Stop() {
		<-done
		return context.DeadlineExceeded
	}
	return err
}

func (w *worker) stop() {
	if w.idle != nil {
		w.idle.Stop()
		w.idle = nil
	}
	if w.cmd == nil {
		return
	}
	w.in.Close()
	_ = w.cmd.Process.Kill()
	_ = w.cmd.Wait()
	w.cmd, w.in, w.out = nil, nil, nil
	w.id, w.source = "", ""
}

func (p *Pool) Close() {
	p.cacheMu.Lock()
	p.closed = true
	dir := p.cacheDir
	p.cacheMu.Unlock()
	for i := range p.workers {
		w := &p.workers[i]
		w.mu.Lock()
		w.stop()
		w.mu.Unlock()
	}
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}
