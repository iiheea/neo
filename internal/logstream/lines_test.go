package logstream

import (
	"errors"
	"io"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLongProcessLineDoesNotDiscardFollowingErrors(t *testing.T) {
	var lines []string
	input := strings.Repeat("雨", 100000) + "\n\r\nnext meaningful failure\r\nlast unterminated line"
	if err := Read(strings.NewReader(input), func(s string) { lines = append(lines, s) }); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 3 || len(lines[0]) > 2403 || !utf8.ValidString(lines[0]) || !strings.HasSuffix(lines[0], "…") || lines[1] != "next meaningful failure" || lines[2] != "last unterminated line" {
		t.Fatalf("log stream lost bounds, Unicode or later records: count=%d", len(lines))
	}
}

type brokenReader struct{}

func (brokenReader) Read(p []byte) (int, error) {
	copy(p, "partial error")
	return len("partial error"), io.ErrUnexpectedEOF
}
func TestReadFailureKeepsPartialRecordAndReturnsCause(t *testing.T) {
	var lines []string
	err := Read(brokenReader{}, func(s string) { lines = append(lines, s) })
	if !errors.Is(err, io.ErrUnexpectedEOF) || len(lines) != 1 || lines[0] != "partial error" {
		t.Fatal("process read failure was swallowed")
	}
}
