package feature

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"github.com/nekomeowww/rc/enva/pkg/devcontainer"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

// LayerPuller pulls one layer of an OCI artifact.
type LayerPuller interface {
	PullLayer(ctx context.Context, ref string, mediaType types.MediaType) (v1.Layer, error)
}

// Prepared is a fetched, validated, and unpacked Dev Container Feature
// whose install script the run stage executes from Dir.
type Prepared struct {
	devcontainer.Feature

	Digest string
	Dir    string
}

// Fetch pulls the layers of Dev Container Features, unpacks each into a
// directory under cacheDir named by its digest, parses
// devcontainer-feature.json and checks it with CheckAllowed, and returns
// them in install order (see devcontainer.SortByInstallOrder).
func Fetch(
	ctx context.Context,
	reg LayerPuller,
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

	// TODO: fetch the features concurrently (errgroup) if fetching them one
	// after another shows up in build latency; their order does not matter
	// until they are sorted for install.
	prepared := make([]Prepared, 0, len(features))
	for _, feat := range features {
		layer, err := reg.PullLayer(ctx, feat.Ref, devcontainer.FeatureLayerMediaType)
		if err != nil {
			return nil, fmt.Errorf("pull feature %q: %w", feat.Ref, err)
		}
		digest, err := layer.Digest()
		if err != nil {
			return nil, fmt.Errorf("feature %q: %w", feat.Ref, err)
		}

		destDir := filepath.Join(cacheDir, digest.Hex)
		metaPath := filepath.Join(destDir, devcontainer.FeatureMetadataFile)
		if _, statErr := os.Stat(metaPath); errors.Is(statErr, os.ErrNotExist) {
			if err := extractLayer(layer, destDir); err != nil {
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

		f := feat.ToDevcontainer()
		f.Metadata = meta
		prepared = append(prepared, Prepared{
			Feature: f,
			Digest:  digest.String(),
			Dir:     destDir,
		})
	}

	return devcontainer.SortByInstallOrder(prepared, func(p Prepared) devcontainer.Feature {
		return p.Feature
	})
}

// extractLayer unpacks layer into dir. It reads the layer as stored, not
// decompressed by its media type: Feature layers are usually plain POSIX
// tar even when their title annotation ends in ".tgz". A layer whose
// content does not match its digest leaves no directory behind.
func extractLayer(layer v1.Layer, dir string) error {
	rc, err := layer.Compressed()
	if err != nil {
		return err
	}
	err = errors.Join(ExtractTar(rc, dir), rc.Close())
	if err != nil {
		return errors.Join(err, os.RemoveAll(dir))
	}

	return nil
}
