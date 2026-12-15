//go:build darwin || linux

package cli

import (
	"os"
	"syscall"
	"unsafe"
)

func terminalSize(f *os.File) (int, int) {
	var ws [4]uint16
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&ws)))
	if errno != 0 {
		return 0, 0
	}
	return int(ws[1]), int(ws[0])
}
