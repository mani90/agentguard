//go:build darwin

package monitor

import (
	"io"
	"os"
	"syscall"
	"unsafe"
)

func prepareTerminalInput(in io.Reader) (io.Reader, func(), bool) {
	f, ok := in.(*os.File)
	if !ok {
		return in, func() {}, false
	}
	var old syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGETA), uintptr(unsafe.Pointer(&old)))
	if errno != 0 {
		return in, func() {}, false
	}
	raw := old
	raw.Lflag &^= syscall.ICANON | syscall.ECHO | syscall.ISIG
	// Block until a key is available. A zero VMIN makes reads time out and
	// surface as EOF, which would make the inspector exit while idle.
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0
	_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCSETA), uintptr(unsafe.Pointer(&raw)))
	if errno != 0 {
		return in, func() {}, false
	}
	restore := func() {
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCSETA), uintptr(unsafe.Pointer(&old)))
	}
	return f, restore, true
}
