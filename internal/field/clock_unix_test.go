//go:build linux || darwin

package field

import (
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSetUnixClockErrors(t *testing.T) {
	target := time.Unix(1796560000, 999999999)
	for _, tc := range []struct {
		err  error
		want string
	}{{syscall.EPERM, "权限不足"}, {syscall.EINVAL, "Unix 秒 1796560000"}} {
		err := setUnixClock(target, func(tv *syscall.Timeval) error {
			if tv.Sec != target.Unix() || tv.Usec != 999999 {
				t.Fatal(tv)
			}
			return tc.err
		})
		if !errors.Is(err, tc.err) || !strings.Contains(err.Error(), tc.want) || (tc.err == syscall.EINVAL && strings.Contains(err.Error(), "权限")) {
			t.Fatal(err)
		}
	}
}
