package feature

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nekomeowww/rc/envbuild/pkg/devcontainer"
	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

// BlobPuller pulls the OCI artifact of a Dev Container Feature.
type BlobPuller interface {
	PullFeatureBlob(ctx context.Context, ref string) (digest string, blob []byte, err error)
}

// Prepared is a pre-fetched, validated, and unpacked Dev Container
// Feature whose install script the run stage executes from Dir.
type Prepared struct {
	devcontainer.Feature

	Digest string
	Dir    string
}

// Prefetch pulls Dev Container Feature OCI blobs, sniffs uncompressed
// POSIX tar vs gzip, unpacks them into digest-keyed directories under cacheDir,
// parses devcontainer-feature.json and checks it with CheckAllowed, and
// returns them in install order (see devcontainer.InstallOrder).
func Prefetch(
	ctx context.Context,
	reg BlobPuller,
	features []envspec.DevContainerFeature,
	cacheDir string,
) ([]Prepared, error) {
	if len(features) == 0 {
		return nil, nil
	}
	if reg == nil {
		return nil, errors.New("registry client is nil")
	}
	if strings.TrimSpace(cacheDir) == "" {
		return nil, errors.New("feature cache directory must not be empty")
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, fmt.Errorf("create feature cache dir: %w", err)
	}

	prepared := make([]Prepared, 0, len(features))
	for _, feat := range features {
		digest, blob, err := reg.PullFeatureBlob(ctx, feat.Ref)
		if err != nil {
			return nil, fmt.Errorf("pull feature %q: %w", feat.Ref, err)
		}

		dirKey := sanitizeDigestKey(digest)
		destDir := filepath.Join(cacheDir, dirKey)
		metaPath := filepath.Join(destDir, devcontainer.FeatureMetadataFile)

		if _, statErr := os.Stat(metaPath); errors.Is(statErr, os.ErrNotExist) {
			if err := ExtractTar(blob, destDir); err != nil {
				return nil, fmt.Errorf("extract feature %q: %w", feat.Ref, err)
			}
		}

		metaRaw, err := os.ReadFile(metaPath)
		if err != nil {
			return nil, fmt.Errorf("read %s for feature %q: %w", devcontainer.FeatureMetadataFile, feat.Ref, err)
		}
		meta, err := devcontainer.ParseFeatureMetadata(metaRaw)
		if err != nil {
			return nil, fmt.Errorf("feature %q: %w", feat.Ref, err)
		}
		if err := meta.CheckAllowed(); err != nil {
			return nil, err
		}

		f := devcontainer.FeatureFromEnvSpec(feat)
		f.Metadata = meta
		prepared = append(prepared, Prepared{
			Feature: f,
			Digest:  digest,
			Dir:     destDir,
		})
	}

	return Sort(prepared)
}

// Sort orders features for install with devcontainer.InstallOrder.
func Sort(features []Prepared) ([]Prepared, error) {
	refs := make([]devcontainer.Feature, 0, len(features))
	for _, f := range features {
		refs = append(refs, f.Feature)
	}
	order, err := devcontainer.InstallOrder(refs)
	if err != nil {
		return nil, err
	}

	sorted := make([]Prepared, 0, len(features))
	for _, i := range order {
		sorted = append(sorted, features[i])
	}

	return sorted, nil
}

func sanitizeDigestKey(digest string) string {
	s := strings.TrimPrefix(digest, "sha256:")
	s = strings.ReplaceAll(s, ":", "-")
	s = strings.ReplaceAll(s, "/", "-")
	if s == "" {
		return "unknown"
	}
	return s
}
