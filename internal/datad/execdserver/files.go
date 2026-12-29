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

package execdserver

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/nekomeowww/rc/pkg/apierrors"
	"github.com/nekomeowww/rc/pkg/echox"
	"github.com/nekomeowww/rc/pkg/execd"
)

const (
	codeFileNotFound  apierrors.Code = "FILE_NOT_FOUND"
	codeInvalidMode   apierrors.Code = "INVALID_MODE"
	codeIsDirectory   apierrors.Code = "IS_DIRECTORY"
	codeNotADirectory apierrors.Code = "NOT_A_DIRECTORY"
	codeUploadFailed  apierrors.Code = "UPLOAD_FAILED"
	codeReplaceFailed apierrors.Code = "REPLACE_FAILED"
)

func (s *Server) handleFilesInfo(c *echo.Context) (echox.Response, error) {
	paths := c.Request().URL.Query()["path"]
	if len(paths) == 0 {
		return nil, apierrors.BadRequest("at least one path query parameter is required").WithCode(codeMissingQueryParam)
	}

	result := make(map[string]execd.FileInfo, len(paths))

	for _, raw := range paths {
		resolved := s.resolvePath(raw)

		info, err := s.statFileInfo(resolved)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, apierrors.NotFound(fmt.Sprintf("path %q does not exist", resolved)).WithCode(codeFileNotFound)
			}

			return nil, apierrors.Internal(err.Error()).WithCode("STAT_FAILED")
		}

		result[raw] = info
	}

	return echox.OK(result), nil
}

func (s *Server) handleRemoveFiles(c *echo.Context) (echox.Response, error) {
	paths := c.Request().URL.Query()["path"]
	if len(paths) == 0 {
		return nil, apierrors.BadRequest("at least one path query parameter is required").WithCode(codeMissingQueryParam)
	}

	for _, raw := range paths {
		resolved := s.resolvePath(raw)

		info, err := os.Lstat(resolved)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}

			return nil, apierrors.Internal(err.Error()).WithCode("REMOVE_FAILED")
		}

		if info.IsDir() {
			return nil, apierrors.BadRequest(fmt.Sprintf("path %q is a directory; use DELETE /directories", resolved)).WithCode(codeIsDirectory)
		}

		err = os.Remove(resolved)
		if err != nil {
			return nil, apierrors.Internal(err.Error()).WithCode("REMOVE_FAILED")
		}
	}

	return echox.NoContentResponse{Status: http.StatusOK}, nil
}

func (s *Server) handleChmodFiles(c *echo.Context) (echox.Response, error) {
	var body map[string]execd.Permission

	err := json.NewDecoder(c.Request().Body).Decode(&body)
	if err != nil {
		return nil, apierrors.BadRequest(err.Error()).WithCode(codeInvalidRequestBody)
	}

	for raw, perm := range body {
		resolved := s.resolvePath(raw)

		mode, err := execd.ParseOctalMode(perm.Mode, 0o644)
		if err != nil {
			return nil, apierrors.BadRequest(err.Error()).WithCode(codeInvalidMode)
		}

		err = os.Chmod(resolved, mode)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, apierrors.NotFound(err.Error()).WithCode(codeFileNotFound)
			}

			return nil, apierrors.Internal(err.Error()).WithCode("CHMOD_FAILED")
		}
	}

	return echox.NoContentResponse{Status: http.StatusOK}, nil
}

func (s *Server) handleRenameFiles(c *echo.Context) (echox.Response, error) {
	var items []execd.RenameFileItem

	err := json.NewDecoder(c.Request().Body).Decode(&items)
	if err != nil {
		return nil, apierrors.BadRequest(err.Error()).WithCode(codeInvalidRequestBody)
	}

	for _, item := range items {
		if strings.TrimSpace(item.Src) == "" || strings.TrimSpace(item.Dest) == "" {
			return nil, apierrors.BadRequest("src and dest must be non-empty").WithCode(codeInvalidRequestBody)
		}
	}

	for _, item := range items {
		src := s.resolvePath(item.Src)

		dst := s.resolvePath(item.Dest)

		err := os.Rename(src, dst)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, apierrors.NotFound(err.Error()).WithCode(codeFileNotFound)
			}

			return nil, apierrors.Internal(err.Error()).WithCode("RENAME_FAILED")
		}
	}

	return echox.NoContentResponse{Status: http.StatusOK}, nil
}

func (s *Server) handleSearchFiles(c *echo.Context) (echox.Response, error) {
	rawPath := strings.TrimSpace(c.QueryParam("path"))
	if rawPath == "" {
		return nil, apierrors.BadRequest("path query parameter is required").WithCode(codeMissingQueryParam)
	}

	pattern := strings.TrimSpace(c.QueryParam("pattern"))
	if pattern == "" {
		pattern = "**"
	}

	root := s.resolvePath(rawPath)

	info, err := os.Stat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, apierrors.NotFound(err.Error()).WithCode(codeFileNotFound)
		}

		return nil, apierrors.Internal(err.Error()).WithCode("SEARCH_FAILED")
	}

	if !info.IsDir() {
		return nil, apierrors.BadRequest(fmt.Sprintf("path %q is not a directory", root)).WithCode(codeNotADirectory)
	}

	matches := make([]execd.FileInfo, 0)

	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if p == root || d.IsDir() {
			return nil
		}

		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil //nolint:nilerr // skip entries that cannot be made relative to root
		}

		if !execd.MatchGlob(pattern, filepath.ToSlash(rel), d.Name()) {
			return nil
		}

		fi, statErr := s.statFileInfo(p)
		if statErr == nil {
			matches = append(matches, fi)
		}

		return nil
	})
	if walkErr != nil {
		return nil, apierrors.Internal(walkErr.Error()).WithCode("SEARCH_FAILED")
	}

	return echox.OK(matches), nil
}

func (s *Server) handleReplaceContent(c *echo.Context) (echox.Response, error) {
	var body map[string]execd.ReplaceFileContentItem

	err := json.NewDecoder(c.Request().Body).Decode(&body)
	if err != nil {
		return nil, apierrors.BadRequest(err.Error()).WithCode(codeInvalidRequestBody)
	}

	verbose := strings.EqualFold(c.QueryParam("verbose"), "true")
	results := make(map[string]execd.ReplaceFileContentResult, len(body))

	for raw, item := range body {
		if item.Old == "" {
			return nil, apierrors.BadRequest("old string must not be empty").WithCode(codeInvalidRequestBody)
		}

		resolved := s.resolvePath(raw)

		stat, err := os.Stat(resolved)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, apierrors.NotFound(err.Error()).WithCode(codeFileNotFound)
			}

			return nil, apierrors.Internal(err.Error()).WithCode(codeReplaceFailed)
		}

		data, err := os.ReadFile(resolved)
		if err != nil {
			return nil, apierrors.Internal(err.Error()).WithCode(codeReplaceFailed)
		}

		original := string(data)

		count := strings.Count(original, item.Old)

		if count > 0 {
			updated := strings.ReplaceAll(original, item.Old, item.New)

			err := os.WriteFile(resolved, []byte(updated), stat.Mode().Perm())
			if err != nil {
				return nil, apierrors.Internal(err.Error()).WithCode(codeReplaceFailed)
			}
		}

		results[raw] = execd.ReplaceFileContentResult{ReplacedCount: count}
	}

	if verbose {
		return echox.OK(results), nil
	}

	return echox.NoContentResponse{Status: http.StatusOK}, nil
}

func (s *Server) handleUploadFiles(c *echo.Context) (echox.Response, error) {
	reader, err := c.Request().MultipartReader()
	if err != nil {
		return nil, apierrors.BadRequest("expected multipart/form-data").WithCause(err).WithCode(codeInvalidRequestBody)
	}

	var pendingMeta *execd.FileMetadata

	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, apierrors.BadRequest(err.Error()).WithCode(codeInvalidRequestBody)
		}

		switch part.FormName() {
		case "metadata":
			var meta execd.FileMetadata

			decErr := json.NewDecoder(part).Decode(&meta)
			if decErr != nil {
				_ = part.Close()
				return nil, apierrors.BadRequest(decErr.Error()).WithCode("INVALID_METADATA")
			}

			_ = part.Close()
			pendingMeta = &meta
		case "file":
			targetRaw := ""
			modeVal := 0

			if pendingMeta != nil {
				targetRaw = pendingMeta.Path
				modeVal = pendingMeta.Mode
				pendingMeta = nil
			}

			if targetRaw == "" {
				targetRaw = part.FileName()
			}

			if strings.TrimSpace(targetRaw) == "" {
				_ = part.Close()
				return nil, apierrors.BadRequest("upload requires metadata.path or filename").WithCode("MISSING_PATH")
			}

			resolved := s.resolvePath(targetRaw)

			err := os.MkdirAll(filepath.Dir(resolved), 0o755)
			if err != nil {
				_ = part.Close()
				return nil, apierrors.Internal(err.Error()).WithCode(codeUploadFailed)
			}

			mode, err := execd.ParseOctalMode(modeVal, 0o644)
			if err != nil {
				_ = part.Close()
				return nil, apierrors.BadRequest(err.Error()).WithCode(codeInvalidMode)
			}

			out, err := os.OpenFile(resolved, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				_ = part.Close()
				return nil, apierrors.Internal(err.Error()).WithCode(codeUploadFailed)
			}

			// OpenFile preserves existing permission bits on overwrite and
			// applies the process umask on create; enforce the requested mode.
			chmodErr := out.Chmod(mode)
			if chmodErr != nil {
				_ = out.Close()
				_ = part.Close()

				return nil, apierrors.Internal(chmodErr.Error()).WithCode(codeUploadFailed)
			}

			_, copyErr := io.Copy(out, part)
			if copyErr != nil {
				_ = out.Close()
				_ = part.Close()

				return nil, apierrors.Internal(copyErr.Error()).WithCode(codeUploadFailed)
			}

			_ = out.Close()
			_ = part.Close()
		default:
			_ = part.Close()
		}
	}

	return echox.NoContentResponse{Status: http.StatusOK}, nil
}

func (s *Server) handleDownloadFile(c *echo.Context) (echox.Response, error) {
	w, r := c.Response(), c.Request()

	rawPath := strings.TrimSpace(c.QueryParam("path"))
	if rawPath == "" {
		return nil, apierrors.BadRequest("path query parameter is required").WithCode(codeMissingQueryParam)
	}

	rawOffset := strings.TrimSpace(c.QueryParam("offset"))
	rawLimit := strings.TrimSpace(c.QueryParam("limit"))

	hasLineParams := rawOffset != "" || rawLimit != ""
	if hasLineParams && r.Header.Get("Range") != "" {
		return nil, apierrors.BadRequest("offset/limit are mutually exclusive with Range header").WithCode("CONFLICTING_PARAMETERS")
	}

	resolved := s.resolvePath(rawPath)

	info, err := os.Stat(resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, apierrors.NotFound(err.Error()).WithCode(codeFileNotFound)
		}

		return nil, apierrors.Internal(err.Error()).WithCode("DOWNLOAD_FAILED")
	}

	if info.IsDir() {
		return nil, apierrors.BadRequest(fmt.Sprintf("path %q is a directory", resolved)).WithCode(codeIsDirectory)
	}

	file, err := os.Open(resolved)
	if err != nil {
		return nil, apierrors.Internal(err.Error()).WithCode("DOWNLOAD_FAILED")
	}

	defer func() { _ = file.Close() }()

	if hasLineParams { //nolint:nestif // legacy multi-step branch
		offset := 1

		if rawOffset != "" {
			parsed, parseErr := strconv.Atoi(rawOffset)
			if parseErr != nil || parsed < 1 {
				return nil, apierrors.BadRequest("offset must be >= 1").WithCode(codeInvalidQueryParam)
			}

			offset = parsed
		}

		limit := -1

		if rawLimit != "" {
			parsed, parseErr := strconv.Atoi(rawLimit)
			if parseErr != nil || parsed < 1 {
				return nil, apierrors.BadRequest("limit must be >= 1").WithCode(codeInvalidQueryParam)
			}

			limit = parsed
		}

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)

		reader := bufio.NewReader(file)
		lineNo := 0
		emitted := 0

		for {
			line, readErr := reader.ReadString('\n')
			if len(line) > 0 {
				lineNo++
				if lineNo >= offset {
					if limit > 0 && emitted >= limit {
						break
					}

					_, _ = io.WriteString(w, line)
					emitted++
				}
			}

			if readErr != nil {
				break
			}
		}

		return nil, nil
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(resolved)))
	http.ServeContent(w, r, filepath.Base(resolved), info.ModTime(), file)

	return nil, nil
}

func (s *Server) handleListDirectory(c *echo.Context) (echox.Response, error) {
	rawPath := strings.TrimSpace(c.QueryParam("path"))
	if rawPath == "" {
		return nil, apierrors.BadRequest("path query parameter is required").WithCode(codeMissingQueryParam)
	}

	depth := 1

	if rawDepth := strings.TrimSpace(c.QueryParam("depth")); rawDepth != "" {
		parsed, err := strconv.Atoi(rawDepth)
		if err != nil || parsed < 0 {
			return nil, apierrors.BadRequest("depth must be >= 0").WithCode(codeInvalidQueryParam)
		}

		depth = parsed
	}

	resolved := s.resolvePath(rawPath)

	linfo, err := os.Lstat(resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, apierrors.NotFound(err.Error()).WithCode("DIRECTORY_NOT_FOUND")
		}

		return nil, apierrors.Internal(err.Error()).WithCode("LIST_FAILED")
	}

	if linfo.Mode()&os.ModeSymlink != 0 {
		return nil, apierrors.BadRequest("root path cannot be a symbolic link").WithCode("SYMLINK_NOT_ALLOWED")
	}

	if !linfo.IsDir() {
		return nil, apierrors.BadRequest(fmt.Sprintf("path %q is not a directory", resolved)).WithCode(codeNotADirectory)
	}

	entries := make([]execd.FileInfo, 0)
	if depth > 0 {
		err := s.listRecursive(resolved, 1, depth, &entries)
		if err != nil {
			return nil, apierrors.Internal(err.Error()).WithCode("LIST_FAILED")
		}
	}

	return echox.OK(entries), nil
}

func (s *Server) listRecursive(dir string, currentDepth, maxDepth int, out *[]execd.FileInfo) error {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read dir: %w", err)
	}

	slices.SortFunc(dirEntries, func(a, b os.DirEntry) int {
		return cmp.Compare(a.Name(), b.Name())
	})

	for _, entry := range dirEntries {
		full := filepath.Join(dir, entry.Name())

		fi, err := s.statFileInfo(full)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}

			return err
		}

		*out = append(*out, fi)
		if fi.Type == "directory" && currentDepth < maxDepth {
			err := s.listRecursive(full, currentDepth+1, maxDepth, out)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func (s *Server) handleMakeDirs(c *echo.Context) (echox.Response, error) {
	var body map[string]execd.Permission

	err := json.NewDecoder(c.Request().Body).Decode(&body)
	if err != nil {
		return nil, apierrors.BadRequest(err.Error()).WithCode(codeInvalidRequestBody)
	}

	for raw, perm := range body {
		resolved := s.resolvePath(raw)

		mode, err := execd.ParseOctalMode(perm.Mode, 0o755)
		if err != nil {
			return nil, apierrors.BadRequest(err.Error()).WithCode(codeInvalidMode)
		}

		err = os.MkdirAll(resolved, mode)
		if err != nil {
			return nil, apierrors.Internal(err.Error()).WithCode("MKDIR_FAILED")
		}
	}

	return echox.NoContentResponse{Status: http.StatusOK}, nil
}

func (s *Server) handleRemoveDirs(c *echo.Context) (echox.Response, error) {
	paths := c.Request().URL.Query()["path"]
	if len(paths) == 0 {
		return nil, apierrors.BadRequest("at least one path query parameter is required").WithCode(codeMissingQueryParam)
	}

	for _, raw := range paths {
		resolved := s.resolvePath(raw)

		err := os.RemoveAll(resolved)
		if err != nil {
			return nil, apierrors.Internal(err.Error()).WithCode("RMDIR_FAILED")
		}
	}

	return echox.NoContentResponse{Status: http.StatusOK}, nil
}

func (s *Server) statFileInfo(path string) (execd.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return execd.FileInfo{}, fmt.Errorf("lstat: %w", err)
	}

	entryType := "other"

	switch {
	case linfo.Mode()&os.ModeSymlink != 0:
		entryType = "symlink"
	case linfo.IsDir():
		entryType = "directory"
	case linfo.Mode().IsRegular():
		entryType = "file"
	}

	modTime := linfo.ModTime().UTC()

	return execd.FileInfo{
		Path:       path,
		Type:       entryType,
		Size:       linfo.Size(),
		ModifiedAt: modTime,
		CreatedAt:  modTime,
		Owner:      s.runtimeUser,
		Group:      s.runtimeUser,
		Mode:       execd.ToOctalInt(linfo.Mode().Perm()),
	}, nil
}
