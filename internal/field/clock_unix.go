//go:build linux || darwin

package field

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func setSystemClock(at time.Time) error {
	return setUnixClock(at, syscall.Settimeofday)
}

func setUnixClock(at time.Time, set func(*syscall.Timeval) error) error {
	// Truncate to whole microseconds before conversion, including just below
	// the next second. Keep the seconds separate to avoid UnixNano overflow.
	tv := syscall.NsecToTimeval(int64(at.Nanosecond()/1000) * 1000)
	tv.Sec = at.Unix()
	err := set(&tv)
	if err == nil {
		return nil
	}
	target := at.UTC().Format(time.RFC3339Nano)
	switch {
	case errors.Is(err, syscall.EINVAL):
		if runtime.GOOS == "linux" {
			var mono unix.Timespec
			if unix.ClockGettime(unix.CLOCK_MONOTONIC, &mono) == nil && at.Before(time.Unix(int64(mono.Sec), int64(mono.Nsec))) {
				return fmt.Errorf("原子钟目标时间 %s（Unix 秒 %d）低于 Linux 当前可设置的最早时间，请检查原子钟读数：%w", target, at.Unix(), err)
			}
		}
		return fmt.Errorf("系统拒绝目标时间 %s（Unix 秒 %d），请核对原子钟的 Unix 秒读数：%w", target, at.Unix(), err)
	case errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EACCES):
		return fmt.Errorf("设置系统时间 %s 权限不足（Linux 需要 CAP_SYS_TIME，macOS 需要管理员权限）：%w", target, err)
	default:
		return fmt.Errorf("设置系统时间 %s 失败：%w", target, err)
	}
}
