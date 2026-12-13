// Package logstream drains process output with bounded per-line memory. A long
// line is shortened without abandoning the pipe or losing later records.
package logstream

import (
	"bufio"
	"errors"
	"io"
	"strings"
)

func Read(r io.Reader, emit func(string)) error {
	const maxBytes = 2400 // At most 600 full-width Unicode code points.
	reader := bufio.NewReaderSize(r, 4096)
	line := make([]byte, 0, maxBytes)
	shortened := false
	for {
		chunk, err := reader.ReadSlice('\n')
		remaining := maxBytes - len(line)
		line = append(line, chunk[:min(len(chunk), remaining)]...)
		shortened = shortened || len(chunk) > remaining
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		text := strings.TrimRight(strings.ToValidUTF8(string(line), ""), "\r\n")
		if shortened {
			text += "…"
		}
		if strings.TrimSpace(text) != "" {
			emit(text)
		}
		line = line[:0]
		shortened = false
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
