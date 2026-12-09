package utils

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
)

// redacted replaces every secret value RedactWriter finds.
const redacted = "***"

// RedactWriter writes everything it receives to an underlying writer with
// secret values replaced, a whole line at a time, so a secret split across
// two writes is still found. Call Flush after the last write to emit a final
// partial line.
type RedactWriter struct {
	w        io.Writer
	replacer *strings.Replacer
	pending  []byte
}

// NewRedactWriter redacts the values of secrets from what it writes to w. A
// multi-line secret, such as a private key, is redacted line by line.
//
// NOTICE: only the exact bytes of each secret line are replaced. A step that
// prints a secret transformed (base64, JSON- or URL-escaped, cut in the
// middle, or with "\n" written as two characters) still leaks it to the
// container log and the failed step's logTail. Output without a newline,
// such as a progress bar redrawn with "\r", stays buffered until the next
// newline or Flush.
func NewRedactWriter(w io.Writer, secrets map[string][]byte) *RedactWriter {
	var lines []string

	for _, value := range secrets {
		for line := range strings.Lines(string(value)) {
			if line = strings.TrimRight(line, "\r\n"); line != "" {
				lines = append(lines, line)
			}
		}
	}
	// strings.Replacer tries the old strings in argument order at each
	// position, so longer values come first and a secret that contains
	// another is replaced whole.
	slices.SortFunc(lines, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), strings.Compare(a, b))
	})

	lines = slices.Compact(lines)

	oldnew := make([]string, 0, 2*len(lines))

	for _, line := range lines {
		oldnew = append(oldnew, line, redacted)
	}

	return &RedactWriter{
		w:        w,
		replacer: strings.NewReplacer(oldnew...),
	}
}

// Write buffers p and writes every complete line received so far, redacted.
func (r *RedactWriter) Write(p []byte) (int, error) {
	r.pending = append(r.pending, p...)

	end := bytes.LastIndexByte(r.pending, '\n')
	if end < 0 {
		return len(p), nil
	}

	_, err := r.replacer.WriteString(r.w, string(r.pending[:end+1]))
	if err != nil {
		return 0, fmt.Errorf("write string: %w", err)
	}

	r.pending = append(r.pending[:0], r.pending[end+1:]...)

	return len(p), nil
}

// Flush writes the buffered partial line, redacted.
func (r *RedactWriter) Flush() error {
	if len(r.pending) == 0 {
		return nil
	}

	_, err := r.replacer.WriteString(r.w, string(r.pending))
	r.pending = r.pending[:0]

	if err != nil {
		return fmt.Errorf("write string: %w", err)
	}

	return nil
}

// Redact returns s with the secret values replaced.
func (r *RedactWriter) Redact(s string) string {
	return r.replacer.Replace(s)
}
