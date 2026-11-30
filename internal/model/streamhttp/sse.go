package streamhttp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/jiangbo202/pigo/internal/model"
)

const MaxEventBytes = 128 << 10

type Reader struct {
	lines     *bufio.Scanner
	firstLine bool
	maxBytes  int
}

func NewReader(r io.Reader) *Reader {
	return NewReaderWithLimit(r, MaxEventBytes)
}

func NewReaderWithLimit(r io.Reader, maxBytes int) *Reader {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), maxBytes+2)
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		return scanLine(data, atEOF, maxBytes)
	})
	return &Reader{lines: scanner, firstLine: true, maxBytes: maxBytes}
}

// SSE accepts LF, CRLF and CR line endings. A final unterminated line
// cannot close an event because dispatch requires a blank line.
func scanLine(data []byte, atEOF bool, maxBytes int) (int, []byte, error) {
	i := bytes.IndexAny(data, "\r\n")
	if i > maxBytes || (i < 0 && len(data) > maxBytes) {
		return 0, nil, fmt.Errorf("%w: SSE line too large", model.ErrProtocol)
	}
	if i >= 0 {
		end := i + 1
		if data[i] == '\r' {
			if end == len(data) && !atEOF {
				return 0, nil, nil
			}
			if end < len(data) && data[end] == '\n' {
				end++
			}
		}
		return end, data[:i], nil
	}
	return 0, nil, nil
}

func (r *Reader) Next() ([]byte, error) {
	var data []byte
	for r.lines.Scan() {
		line := r.lines.Bytes()
		if r.firstLine {
			line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
			r.firstLine = false
		}
		if len(line) == 0 {
			if len(data) == 0 {
				continue
			}
			return data[:len(data)-1], nil
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		if !bytes.Equal(field, []byte("data")) {
			continue
		}
		value = bytes.TrimPrefix(value, []byte(" "))
		if len(data)+len(value)+1 > r.maxBytes {
			return nil, fmt.Errorf("%w: SSE event too large", model.ErrProtocol)
		}
		if !utf8.Valid(value) {
			return nil, fmt.Errorf("%w: SSE data is not UTF-8", model.ErrProtocol)
		}
		data = append(data, value...)
		data = append(data, '\n')
	}
	if err := r.lines.Err(); errors.Is(err, model.ErrProtocol) || errors.Is(err, model.ErrModelIdleTimeout) {
		return nil, err
	}
	return nil, fmt.Errorf("%w: missing SSE terminator", model.ErrInterrupted)
}
