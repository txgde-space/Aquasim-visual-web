package fieldtrials

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"aquasim-standalone/internal/childproc"
)

type launch struct {
	id     string
	done   chan struct{}
	cancel context.CancelCauseFunc
}

var errTrialStopped = errors.New("用户停止试验")

func (s *Service) stopRun(ctx context.Context, dir string) (run, error) {
	s.runMu.Lock()
	var done <-chan struct{}
	for _, job := range s.active {
		if job.id == filepath.Base(dir) {
			job.cancel(errTrialStopped)
			done = job.done
			break
		}
	}
	s.runMu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return run{}, ctx.Err()
		}
	}
	info, _, err := s.readRun(dir)
	return info, err
}

func (cfg settings) resolveRoot(library string) (string, error) {
	name := cfg.WorkingDir
	if cfg.NS3Root != nil {
		name = *cfg.NS3Root
	}

	if !filepath.IsAbs(name) {
		name = filepath.Join(library, name)
	}
	name, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(name)
	if err != nil || !st.IsDir() {
		return "", bad("ns-3 运行根目录不可用：" + name)
	}
	return name, nil
}

// Read one bounded slice. Checking the process state before stat keeps the final bytes visible.
func (s *Service) launchOutput(w http.ResponseWriter, r *http.Request, dir string) error {
	info, _, err := s.readRun(dir)
	if err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(dir, "launch.log"))
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="launch-`+info.ID+`.log"`)
		http.ServeContent(w, r, "launch.log", st.ModTime(), io.NewSectionReader(f, 0, st.Size()))
		return nil
	}
	const chunkSize = 64 << 10
	offset := max(int64(0), st.Size()-chunkSize)
	if cursor := r.URL.Query().Get("offset"); cursor != "" {
		offset, err = strconv.ParseInt(cursor, 10, 64)
		if err != nil || offset < 0 || offset > st.Size() {
			return bad("运行日志游标无效")
		}
	}
	length := min(st.Size()-offset, chunkSize)
	w.Header().Set("X-Next-Offset", strconv.FormatInt(offset+length, 10))
	w.Header().Set("X-Log-Complete", strconv.FormatBool(info.State != "running" && offset+length == st.Size()))
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	_, err = io.Copy(w, io.NewSectionReader(f, offset, length))
	return err
}

// Only scripts installed by the server operator in the experiment library are runnable.
func (s *Service) libraryScript(name string) (string, error) {
	root, err := filepath.Abs(s.library)
	if err != nil {
		return "", err
	}
	path := name
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	path = filepath.Clean(path)
	if filepath.Dir(path) != root || filepath.Ext(path) != ".sh" || strings.HasPrefix(filepath.Base(path), ".") {
		return "", bad("请选择 experiments 目录中的 .sh 启动脚本")
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", bad("启动脚本不存在或不是普通文件：" + filepath.Base(path))
	}
	return path, nil
}

func writeRun(dir string, info run) error {
	data, err := json.Marshal(info)
	if err != nil {
		return err
	}
	return save(filepath.Join(dir, "run.json"), data)
}

func (s *Service) readRun(dir string) (run, <-chan struct{}, error) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	var info run
	data, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		return info, nil, err
	}
	if err = json.Unmarshal(data, &info); err != nil {
		return info, nil, err
	}
	if path, err := journalPath(dir); err == nil && nodeFilename.MatchString(filepath.Base(path)) {
		info.Log = path
	}
	if job := s.active[info.Profile]; job != nil && job.id == info.ID {
		return info, job.done, nil
	}
	if info.State == "running" {
		info.State = "interrupted"
	}
	return info, nil, nil
}

func (s *Service) startRun(info run, dir string) error {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.active[info.Profile] != nil {
		return requestError{http.StatusConflict, "该试验正在运行"}
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	script, args := info.Command[0], info.Command[1:]
	// Library scripts copied without execute permission can still run in Bash.
	st, err := os.Stat(script)
	if err != nil {
		return err
	}
	if st.Mode().Perm()&0111 == 0 {
		args = append([]string{"--", script}, args...)
		script = "bash"
	}
	ctx, cancel := context.WithCancelCause(s.ctx)
	cmd := exec.CommandContext(ctx, script, args...)
	childproc.Configure(cmd)
	cmd.Dir = info.WorkingDir
	cmd.Env = append(cmd.Environ(), "AQUASIM_FIELD_LOG="+info.Log, "AQUASIM_FIELD_DIR="+dir)
	if info.Group != "" {
		cmd.Env = append(cmd.Env, "AQUASIM_RUN_ID="+info.Group)
	}
	output, err := os.OpenFile(filepath.Join(dir, "launch.log"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		cancel(nil)
		return err
	}
	if err = writeRun(dir, info); err != nil {
		cancel(nil)
		output.Close()
		return err
	}
	drain, err := startWithOutput(cmd, output)
	if err != nil {
		cancel(nil)
		output.Close()
		os.Remove(filepath.Join(dir, "run.json"))
		return bad("启动失败：" + err.Error())
	}
	job := &launch{id: info.ID, done: make(chan struct{}), cancel: cancel}
	s.active[info.Profile] = job
	s.jobs.Add(1)
	go func() {
		defer s.jobs.Done()
		defer cancel(nil)
		err := cmd.Wait()
		if captureErr := drain(); captureErr != nil {
			log.Printf("记录脚本输出失败: %v", captureErr)
		}
		output.Close()
		s.runMu.Lock()
		defer s.runMu.Unlock()
		if path, pathErr := journalPath(dir); pathErr == nil {
			info.Log = path
		}
		info.Finished = time.Now().UnixMilli()
		info.State = "completed"
		if err != nil {
			info.State = "failed"
			info.Detail = fmt.Sprintf("%s（输出见 %s）", err, filepath.Join(dir, "launch.log"))
			if errors.Is(context.Cause(ctx), errTrialStopped) {
				info.State, info.Detail = "stopped", ""
			} else if s.ctx.Err() != nil {
				info.State = "interrupted"
			}
		}
		if err := writeRun(dir, info); err != nil {
			log.Printf("保存试验运行结果失败: %v", err)
		}
		delete(s.active, info.Profile)
		close(job.done)
	}()
	return nil
}

func startWithFile(cmd *exec.Cmd, output *os.File) (func() error, error) {
	cmd.Stdout, cmd.Stderr = output, output
	return func() error { return nil }, cmd.Start()
}
