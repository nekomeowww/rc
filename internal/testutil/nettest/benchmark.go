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

package nettest

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// BenchmarkUpload prepares one multipart body outside the timed loop.
func BenchmarkUpload(b *testing.B, client *http.Client, url, metadata string, payload []byte) {
	b.Helper()

	var body bytes.Buffer

	writer := multipart.NewWriter(&body)
	if metadata != "" {
		require.NoError(b, writer.WriteField("metadata", metadata))
	}

	file, err := writer.CreateFormFile("file", "upload")
	require.NoError(b, err)
	_, err = file.Write(payload)
	require.NoError(b, err)
	require.NoError(b, writer.Close())
	benchmarkRequest(b, client, "Upload64KiB", url, writer.FormDataContentType(), body.Bytes(), nil, http.StatusOK)
}

// BenchmarkGet checks the response status and optionally its payload.
func BenchmarkGet(b *testing.B, client *http.Client, name, url string, status int, want []byte) {
	b.Helper()
	benchmarkRequest(b, client, name, url, "", nil, want, status)
}

// benchmarkRequest measures a warm loopback round trip through the final response byte.
func benchmarkRequest(b *testing.B, client *http.Client, name, url, contentType string, body, want []byte, status int) {
	b.Helper()
	b.Run(name, func(b *testing.B) {
		method := http.MethodGet
		if body != nil {
			method = http.MethodPost
		}

		request := func() {
			req, err := http.NewRequestWithContext(b.Context(), method, url, bytes.NewReader(body))
			if err != nil {
				b.Fatal(err)
			}

			req.Header.Set("Accept-Encoding", "identity")
			if contentType != "" {
				req.Header.Set("Content-Type", contentType)
			}

			resp, err := client.Do(req)
			if err != nil {
				b.Fatal(err)
			}

			data, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil || resp.StatusCode != status || (want != nil && !bytes.Equal(data, want)) {
				b.Fatalf("%s: HTTP %d, %d bytes, error %v", name, resp.StatusCode, len(data), err)
			}
		}
		request()

		for b.Loop() {
			request()
		}
	})
}
