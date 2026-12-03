package builder

import (
	"bytes"
	"io"
	"slices"
	"strings"
)

const redacted = "***"

// redactor writes everything it receives to w with secret values replaced,
// a whole line at a time, so a secret split across two writes is still
// found. Call Flush after the last write to emit a final partial line.
type redactor struct {
	w       io.Writer
	secrets [][]byte
	pending []byte
}

// newRedactor redacts the values of secrets from what it writes to w. A
// multi-line secret, such as a private key, is redacted line by line.
//
// NOTICE: only the exact bytes of each secret line are replaced. A step that
// prints a secret transformed (base64, JSON- or URL-escaped, cut in the
// middle, or with "\n" written as two characters) still leaks it to the
// container log and the failed step's logTail. Output without a newline,
// such as a progress bar redrawn with "\r", stays buffered until the next
// newline or Flush.
func newRedactor(w io.Writer, secrets map[string][]byte) *redactor {
	r := &redactor{
		w: w,
	}
	for _, value := range secrets {
		for line := range strings.Lines(string(value)) {
			if line = strings.TrimRight(line, "\r\n"); line != "" {
				r.secrets = append(r.secrets, []byte(line))
			}
		}
	}
	// Longer values first, so a secret that contains another is replaced
	// whole.
	slices.SortFunc(r.secrets, func(a, b []byte) int {
		return len(b) - len(a)
	})

	return r
}

func (r *redactor) Write(p []byte) (int, error) {
	r.pending = append(r.pending, p...)
	end := bytes.LastIndexByte(r.pending, '\n')
	if end < 0 {
		return len(p), nil
	}
	if _, err := r.w.Write(r.redact(r.pending[:end+1])); err != nil {
		return 0, err
	}
	r.pending = append(r.pending[:0], r.pending[end+1:]...)

	return len(p), nil
}

// Flush writes the buffered partial line.
func (r *redactor) Flush() error {
	if len(r.pending) == 0 {
		return nil
	}
	_, err := r.w.Write(r.redact(r.pending))
	r.pending = r.pending[:0]

	return err
}

func (r *redactor) redact(b []byte) []byte {
	out := b
	for _, secret := range r.secrets {
		out = bytes.ReplaceAll(out, secret, []byte(redacted))
	}

	return out
}
