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

package device

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxUploadedAppBytes = 2 << 30 // 2 GiB
	appDownloadTimeout  = 5 * time.Minute
)

var appDownloadHTTPClient = &http.Client{
	Timeout: appDownloadTimeout,
}

// stageAppReader writes an uploaded or downloaded app stream into a new temporary
// directory and returns the file path along with a cleanup callback that removes
// the entire staging directory.
func stageAppReader(filename string, r io.Reader) (string, func(), error) {
	base := filepath.Base(strings.TrimSpace(filename))
	if base == "" || base == "." || base == "/" {
		base = "app.ipa"
	}

	tmpDir, err := os.MkdirTemp("", "rc-device-stage-*")
	if err != nil {
		return "", nil, fmt.Errorf("create app staging dir: %w", err)
	}

	cleanup := func() {
		_ = os.RemoveAll(tmpDir)
	}

	dstPath := filepath.Join(tmpDir, base)

	file, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		cleanup()
		return "", nil, fmt.Errorf("create staged app file: %w", err)
	}

	_, copyErr := io.Copy(file, io.LimitReader(r, maxUploadedAppBytes))
	closeErr := file.Close()

	if copyErr != nil {
		cleanup()
		return "", nil, fmt.Errorf("write staged app file: %w", copyErr)
	}

	if closeErr != nil {
		cleanup()
		return "", nil, fmt.Errorf("close staged app file: %w", closeErr)
	}

	return dstPath, cleanup, nil
}

func stageAppFromURL(ctx context.Context, rawURL string) (string, func(), error) {
	if !strings.HasPrefix(rawURL, "https://") && !strings.HasPrefix(rawURL, "http://") {
		return "", nil, errors.New("sourceURL must use http or https scheme")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", nil, fmt.Errorf("invalid sourceURL: %w", err)
	}

	resp, err := appDownloadHTTPClient.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("download sourceURL: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", nil, fmt.Errorf("download sourceURL returned HTTP %d", resp.StatusCode)
	}

	return stageAppReader(req.URL.Path, resp.Body)
}
