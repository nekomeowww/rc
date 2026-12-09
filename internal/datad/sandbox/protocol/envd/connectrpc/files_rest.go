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

package envdconnectrpc

import (
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/labstack/echo/v5"
	"google.golang.org/grpc/codes"

	"github.com/nekomeowww/rc/pkg/apierrors"
	"github.com/nekomeowww/rc/pkg/echox"
	"github.com/nekomeowww/rc/pkg/envd"
)

func (s *Server) handleDownloadFile(c *echo.Context) (echox.Response, error) {
	w, r := c.Response(), c.Request()

	err := s.validateUser(r.URL.Query().Get("username"))
	if err != nil {
		return nil, apierrors.Unauthorized(err.Error())
	}

	rawPath := r.URL.Query().Get("path")
	if strings.TrimSpace(rawPath) == "" {
		return nil, apierrors.BadRequest("path query parameter is required")
	}

	useGzip, err := envd.NegotiateEncoding(r.Header.Get("Accept-Encoding"))
	if err != nil {
		return nil, apierrors.New(http.StatusNotAcceptable, codes.InvalidArgument, apierrors.CodeBadRequest, err.Error())
	}

	resolved := s.resolvePath(rawPath)

	info, err := os.Stat(resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, apierrors.NotFound(fmt.Sprintf("path %q does not exist", resolved))
		}

		return nil, apierrors.Internal(fmt.Sprintf("stat %q", resolved)).WithCause(err)
	}

	if info.IsDir() {
		return nil, apierrors.BadRequest(fmt.Sprintf("path %q is a directory", resolved))
	}

	file, err := os.Open(resolved)
	if err != nil {
		return nil, apierrors.Internal(fmt.Sprintf("open %q", resolved)).WithCause(err)
	}

	defer func() { _ = file.Close() }()

	w.Header().Set("Content-Type", "application/octet-stream")

	if useGzip {
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		gz := gzip.NewWriter(w)
		_, _ = io.Copy(gz, file)
		_ = gz.Close()

		return nil, nil
	}

	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, file)

	return nil, nil
}

func (s *Server) handleUploadFiles(c *echo.Context) (echox.Response, error) {
	r := c.Request()

	err := s.validateUser(r.URL.Query().Get("username"))
	if err != nil {
		return nil, apierrors.Unauthorized(err.Error())
	}

	meta, err := envd.ParseMetadataHeaders(r.Header)
	if err != nil {
		return nil, apierrors.BadRequest(err.Error())
	}

	contentType := r.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(contentType)

	switch {
	case strings.HasPrefix(mediaType, "multipart/"):
		return s.handleMultipartUpload(r, meta)
	default:
		return s.handleOctetStreamUpload(r, meta)
	}
}

func (s *Server) handleOctetStreamUpload(r *http.Request, meta map[string]string) (echox.Response, error) {
	rawPath := r.URL.Query().Get("path")
	if strings.TrimSpace(rawPath) == "" {
		return nil, apierrors.BadRequest("path query parameter is required for octet-stream upload")
	}

	resolved := s.resolvePath(rawPath)

	var body io.Reader = r.Body

	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			return nil, apierrors.BadRequest("invalid gzip body").WithCause(err)
		}

		defer func() { _ = gz.Close() }()

		body = gz
	}

	entry, err := s.writeUploadedFile(resolved, body, meta)
	if err != nil {
		return nil, err
	}

	return echox.OK([]envd.RESTEntryInfo{entry}), nil
}

func (s *Server) handleMultipartUpload(r *http.Request, meta map[string]string) (echox.Response, error) {
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, apierrors.BadRequest("invalid multipart body").WithCause(err)
	}

	queryPath := strings.TrimSpace(r.URL.Query().Get("path"))
	entries := make([]envd.RESTEntryInfo, 0, 1)

	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, apierrors.BadRequest("read multipart part").WithCause(err)
		}

		targetRaw := multipartPartFilename(part)
		if queryPath != "" && (targetRaw == "" || len(entries) == 0 && !strings.Contains(targetRaw, "/")) {
			targetRaw = queryPath
		}

		if strings.TrimSpace(targetRaw) == "" {
			_ = part.Close()
			return nil, apierrors.BadRequest("file part must include a filename or path query parameter")
		}

		resolved := s.resolvePath(targetRaw)
		entry, writeErr := s.writeUploadedFile(resolved, part, meta)
		_ = part.Close()

		if writeErr != nil {
			return nil, writeErr
		}

		entries = append(entries, entry)
	}

	return echox.OK(entries), nil
}

func (s *Server) writeUploadedFile(resolved string, body io.Reader, meta map[string]string) (envd.RESTEntryInfo, error) {
	info, err := os.Stat(resolved)
	if err == nil && info.IsDir() {
		return envd.RESTEntryInfo{}, apierrors.BadRequest(fmt.Sprintf("path %q is a directory", resolved))
	}

	parent := filepath.Dir(resolved)

	err = os.MkdirAll(parent, 0o755)
	if err != nil {
		return envd.RESTEntryInfo{}, apiErrorForFSError(fmt.Sprintf("create parent directory %q", parent), err)
	}

	file, err := os.OpenFile(resolved, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return envd.RESTEntryInfo{}, apiErrorForFSError(fmt.Sprintf("open %q for write", resolved), err)
	}

	_, err = io.Copy(file, body)
	if err != nil {
		_ = file.Close()
		return envd.RESTEntryInfo{}, apiErrorForFSError(fmt.Sprintf("write %q", resolved), err)
	}

	err = file.Close()
	if err != nil {
		return envd.RESTEntryInfo{}, apiErrorForFSError(fmt.Sprintf("close %q", resolved), err)
	}

	s.setFileMetadata(resolved, meta)

	return envd.RESTEntryInfo{
		Path:     resolved,
		Name:     filepath.Base(resolved),
		Type:     "file",
		Metadata: meta,
	}, nil
}

func apiErrorForFSError(contextMsg string, err error) *apierrors.Error {
	if errors.Is(err, syscall.ENOSPC) {
		return apierrors.New(http.StatusInsufficientStorage, codes.ResourceExhausted, apierrors.CodeInternal, contextMsg).WithCause(err)
	}

	return apierrors.Internal(contextMsg).WithCause(err)
}

// multipartPartFilename reads the raw filename parameter from Content-Disposition
// without Go's stdlib filepath.Base stripping, since E2B SDK sends full target
// paths in the multipart filename field.
func multipartPartFilename(part *multipart.Part) string {
	if cd := part.Header.Get("Content-Disposition"); cd != "" {
		_, params, err := mime.ParseMediaType(cd)
		if err == nil {
			if name := params["filename"]; name != "" {
				return name
			}
		}
	}

	return part.FileName()
}
