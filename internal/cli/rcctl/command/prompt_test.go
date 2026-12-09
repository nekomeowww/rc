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
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failingReader struct {
	err error
}

func (reader failingReader) Read([]byte) (int, error) {
	return 0, reader.err
}

type failingWriter struct {
	err error
}

func (writer failingWriter) Write([]byte) (int, error) {
	return 0, writer.err
}

func TestPromptConfirm(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		input  string
		wantOK bool
	}{
		{
			name:   "accepts lowercase y",
			input:  "y\n",
			wantOK: true,
		},
		{
			name:   "accepts mixed-case yes with surrounding whitespace",
			input:  "  YeS \n",
			wantOK: true,
		},
		{
			name:   "accepts y without trailing newline at EOF",
			input:  "y",
			wantOK: true,
		},
		{
			name:   "rejects empty line",
			input:  "\n",
			wantOK: false,
		},
		{
			name:   "rejects immediate EOF",
			input:  "",
			wantOK: false,
		},
		{
			name:   "rejects negative or unrecognized input",
			input:  "no\n",
			wantOK: false,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			accepted, err := PromptConfirm(strings.NewReader(testCase.input), &out, "Proceed? [y/N] ")
			require.NoError(t, err)
			assert.Equal(t, testCase.wantOK, accepted)
			assert.Equal(t, "Proceed? [y/N] ", out.String())
		})
	}

	t.Run("reuses buffered reader across sequential prompts", func(t *testing.T) {
		t.Parallel()

		reader := bufio.NewReader(strings.NewReader("n\nyes\n"))

		var out bytes.Buffer

		first, err := PromptConfirm(reader, &out, "First? ")
		require.NoError(t, err)
		assert.False(t, first)

		second, err := PromptConfirm(reader, &out, "Second? ")
		require.NoError(t, err)
		assert.True(t, second)
		assert.Equal(t, "First? Second? ", out.String())
	})

	t.Run("propagates read and write errors", func(t *testing.T) {
		t.Parallel()

		readErr := errors.New("read failed")
		writeErr := errors.New("write failed")

		var out bytes.Buffer

		_, err := PromptConfirm(failingReader{err: readErr}, &out, "Proceed? ")
		require.ErrorIs(t, err, readErr)

		_, err = PromptConfirm(strings.NewReader("y\n"), failingWriter{err: writeErr}, "Proceed? ")
		require.ErrorIs(t, err, writeErr)

		_, err = PromptConfirm(nil, &out, "Proceed? ")
		require.Error(t, err)

		_, err = PromptConfirm(strings.NewReader("y\n"), nil, "Proceed? ")
		require.Error(t, err)
	})
}
