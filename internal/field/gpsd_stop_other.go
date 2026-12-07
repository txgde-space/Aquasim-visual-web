//go:build !linux

package field

import (
	"errors"
	"net"
)

func stopSharedGPSD(net.Conn) error {
	return errors.New("此平台仅支持断开订阅，结束共享 gpsd 需要 Linux")
}
