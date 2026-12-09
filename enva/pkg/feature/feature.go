// Package feature fetches Dev Container Features for the in-place
// builder: it pulls each Feature's layer from its OCI registry, unpacks
// it, reads and checks its devcontainer-feature.json, and orders the
// Features for install.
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
	"github.com/nekomeowww/rc/enva/pkg/encoding/tar"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

// LayerPuller pulls one layer of an OCI artifact; registry.Client is one.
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
	puller LayerPuller,
	features []envspec.DevContainerFeature,
	cacheDir string,
) ([]Prepared, error) {
	if len(features) == 0 {
		return nil, nil
	}

	if puller == nil {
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
		p, err := fetchOne(ctx, puller, feat, cacheDir)
		if err != nil {
			return nil, err
		}

		prepared = append(prepared, p)
	}

	return devcontainer.SortByInstallOrder(prepared, func(p Prepared) devcontainer.Feature {
		return p.Feature
	})
}

// fetchOne pulls the layer of feat, unpacks it into cacheDir/<digest>
// unless an earlier fetch did, and reads and checks its metadata.
func fetchOne(
	ctx context.Context,
	puller LayerPuller,
	feat envspec.DevContainerFeature,
	cacheDir string,
) (Prepared, error) {
	layer, err := puller.PullLayer(ctx, feat.Ref, devcontainer.FeatureLayerMediaType)
	if err != nil {
		return Prepared{}, fmt.Errorf("pull feature %q: %w", feat.Ref, err)
	}

	digest, err := layer.Digest()
	if err != nil {
		return Prepared{}, fmt.Errorf("feature %q: %w", feat.Ref, err)
	}

	dir := filepath.Join(cacheDir, digest.Hex)

	metaPath := filepath.Join(dir, devcontainer.FeatureMetadataFile)
	if _, err := os.Stat(metaPath); errors.Is(err, os.ErrNotExist) {
		// The layer is read as stored, not decompressed by its media type:
		// Feature layers are usually plain POSIX tar even when their title
		// annotation ends in ".tgz", and tar.Extract detects gzip itself.
		rc, err := layer.Compressed()
		if err != nil {
			return Prepared{}, fmt.Errorf("extract feature %q: %w", feat.Ref, err)
		}

		if err := errors.Join(tar.Extract(rc, dir), rc.Close()); err != nil {
			// A layer whose content does not match its digest leaves no
			// directory behind.
			return Prepared{}, fmt.Errorf("extract feature %q: %w", feat.Ref, errors.Join(err, os.RemoveAll(dir)))
		}
	}

	metaRaw, err := os.ReadFile(metaPath)
	if err != nil {
		return Prepared{}, fmt.Errorf("read %s for feature %q: %w", devcontainer.FeatureMetadataFile, feat.Ref, err)
	}

	meta, err := devcontainer.ParseFeatureMetadata(metaRaw)
	if err != nil {
		return Prepared{}, fmt.Errorf("feature %q: %w", feat.Ref, err)
	}

	if err := meta.CheckAllowed(); err != nil {
		return Prepared{}, err
	}

	f := feat.ToDevcontainer()
	f.Metadata = meta

	return Prepared{
		Feature: f,
		Digest:  digest.String(),
		Dir:     dir,
	}, nil
}
