/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package command

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

// PromptConfirm writes prompt to out, reads a single line from in, and reports
// whether the trimmed answer is "y" or "yes" (case-insensitive). If in is
// already a *bufio.Reader, it is reused directly so callers can issue multiple
// sequential prompts on the same stream without losing buffered bytes.
func PromptConfirm(in io.Reader, out io.Writer, prompt string) (bool, error) {
	if in == nil {
		return false, errors.New("confirmation reader is required")
	}

	if out == nil {
		return false, errors.New("confirmation writer is required")
	}

	_, err := fmt.Fprint(out, prompt)
	if err != nil {
		return false, fmt.Errorf("write confirmation prompt: %w", err)
	}

	reader, ok := in.(*bufio.Reader)
	if !ok {
		reader = bufio.NewReader(in)
	}

	answer, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read confirmation answer: %w", err)
	}

	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}
