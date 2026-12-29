package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

var errTerminalDisconnected = errors.New("terminal disconnected")

// Keep the descriptor available to Bubble Tea for raw mode and input
// cancellation. Its renderer discards write errors and its reader ignores EOF.
type terminalStream struct {
	*os.File
	stop context.CancelCauseFunc
}

func (t terminalStream) Read(p []byte) (int, error) {
	n, err := t.File.Read(p)
	if errors.Is(err, io.EOF) || terminalIOError(err) {
		t.stop(fmt.Errorf("%w: %w", errTerminalDisconnected, err))
	}
	return n, err
}

func (t terminalStream) Write(p []byte) (int, error) {
	n, err := t.File.Write(p)
	t.checkWrite(err)
	return n, err
}

func (t terminalStream) WriteString(s string) (int, error) {
	n, err := t.File.WriteString(s)
	t.checkWrite(err)
	return n, err
}

func (t terminalStream) checkWrite(err error) {
	if terminalIOError(err) {
		t.stop(fmt.Errorf("%w: %w", errTerminalDisconnected, err))
	}
}

func terminalIOError(err error) bool {
	return errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.ENOTTY) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ENOTCONN)
}
