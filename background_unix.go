//go:build !windows

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

const defaultBackground = true

// ExtraFiles[0] is descriptor 3 in the child. Keep it private to this process.
func backgroundReplyPipe() *os.File {
	syscall.CloseOnExec(3)
	return os.NewFile(3, "aquasim-startup")
}

func startBackground(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(cache, "aquasim")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	logPath := filepath.Join(dir, "aquasim.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer logFile.Close()

	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	if err := reader.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return err
	}
	cmd := exec.Command(exe, append([]string{"__background"}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{writer}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		return err
	}
	writer.Close()

	var reply startupReply
	if err := json.NewDecoder(io.LimitReader(reader, 65536)).Decode(&reply); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("后台服务启动未确认（%v），日志 %s", err, logPath)
	}
	if reply.Error != "" {
		_ = cmd.Wait()
		return fmt.Errorf("%s", reply.Error)
	}
	fmt.Printf("AquaSim 已在后台运行（PID %d），监听 %s\n日志 %s\n", cmd.Process.Pid, reply.Address, logPath)
	return cmd.Process.Release()
}
