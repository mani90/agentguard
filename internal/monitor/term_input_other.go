//go:build !darwin

package monitor

import "io"

func prepareTerminalInput(in io.Reader) (io.Reader, func(), bool) {
	return in, func() {}, false
}
