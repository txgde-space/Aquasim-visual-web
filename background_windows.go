package main

import (
	"errors"
	"os"
)

const defaultBackground = false

func backgroundReplyPipe() *os.File { return nil }

func startBackground(args []string) error {
	return errors.New("Windows 上请使用前台模式")
}
