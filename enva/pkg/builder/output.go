package builder

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/nekomeowww/rc/enva/pkg/feature"
)

// envLayerFile is the captured environment layer in the output dir.
const envLayerFile = "layer.tar"

// overlayLayerFile is the captured layer of overlay name in the output dir.
// Overlay names are validated path segments.
func overlayLayerFile(name string) string {
	return "overlay-" + name + ".tar"
}

// OpenOutputFile opens name in the output dir for the publish stage. The run
// stage that wrote the dir runs user code as root, so only a regular file
// directly at that name is accepted: a symlink, FIFO, or device could make
// publish read its own registry credentials or block forever. The run stage
// has exited before publish starts, so the file cannot change in between.
//
// NOTICE: the output dir is not an OCI image layout read with
// go-containerregistry's pkg/v1/layout, although that would carry the
// layers and their digests. layout.Path checks only the last element of a
// blob path, so a symlinked blobs/ or blobs/sha256/ directory leads it out
// of the dir, and it reads index.json with os.ReadFile, which follows a
// symlink and blocks on a FIFO. Revisit if layout reads through os.Root.
// Reference: https://github.com/google/go-containerregistry/blob/v0.22.1/pkg/v1/layout/blob.go#L44-L79
// and https://github.com/google/go-containerregistry/blob/v0.22.1/pkg/v1/layout/index.go#L48
func OpenOutputFile(dir, name string) (io.ReadCloser, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open output dir: %w", err)
	}
	defer func() {
		_ = root.Close()
	}()

	info, err := root.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s in the output dir is a %s, not a regular file", name, describeMode(info.Mode()))
	}

	return root.Open(name)
}

func describeMode(m fs.FileMode) string {
	switch {
	case m&fs.ModeSymlink != 0:
		return "symlink"
	case m.IsDir():
		return "directory"
	case m&fs.ModeNamedPipe != 0:
		return "named pipe"
	case m&fs.ModeDevice != 0:
		return "device"
	default:
		return m.Type().String()
	}
}

// copyFeatures copies the pre-fetched features into dir, because the run
// stage reads the prepared dir read-only and Dev Container Feature install
// scripts may write into their own directory.
func copyFeatures(features []feature.Prepared, dir string) ([]feature.Prepared, error) {
	if len(features) == 0 {
		return features, nil
	}
	out := make([]feature.Prepared, len(features))
	for i, pf := range features {
		dst := filepath.Join(dir, filepath.Base(pf.Dir))
		if err := os.CopyFS(dst, os.DirFS(pf.Dir)); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("copy feature %s: %w", pf.Ref, err)
		}
		pf.Dir = dst
		out[i] = pf
	}

	return out, nil
}

// withFeatures returns prepared with its features replaced.
func withFeatures(prepared *PrepareResult, features []feature.Prepared) *PrepareResult {
	p := *prepared
	p.Features = features

	return &p
}
