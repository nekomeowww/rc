package registry

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// PushRequest asks an ImagePusher to append one layer to a base image, apply
// the config changes, and push the result.
type PushRequest struct {
	// BaseRef is the digest-pinned base image (or index) to build on; empty
	// builds a single-layer image, as for an overlay.
	BaseRef string
	// TargetRef is the tag to push.
	TargetRef string
	// Platform selects the base image from an index.
	Platform ocispecs.Platform
	// Layer opens the uncompressed layer tar.
	Layer func() (io.ReadCloser, error)
	// Env is merged over the base image's environment.
	Env map[string]string
	// Labels are added to the image config.
	Labels     map[string]string
	User       string
	WorkingDir string
	// Progress, when set, receives the bytes pushed so far as the push
	// proceeds, from another goroutine. AppendAndPush returns after the
	// last call.
	Progress func(v1.Update)
}

// inPlaceLayerHistory is the history entry of a captured setup layer.
const inPlaceLayerHistory = "rc enva: setup steps run in place"

// AppendAndPush appends req.Layer to the base image selected by req.Platform,
// merges req.Env into its environment, sets User and WorkingDir, pushes the
// result to req.TargetRef, and returns its manifest digest.
func (c *Client) AppendAndPush(ctx context.Context, req PushRequest) (string, error) {
	if c.optErr != nil {
		return "", c.optErr
	}
	targetRef, err := name.ParseReference(req.TargetRef, c.nameOpts...)
	if err != nil {
		return "", fmt.Errorf("parse target ref %q: %w", req.TargetRef, err)
	}
	base, err := c.pushBase(ctx, req)
	if err != nil {
		return "", err
	}

	layerType := types.DockerLayer
	if mt, err := base.MediaType(); err == nil && mt == types.OCIManifestSchema1 {
		layerType = types.OCILayer
	}
	layer, err := tarball.LayerFromOpener(
		func() (io.ReadCloser, error) {
			return req.Layer()
		},
		tarball.WithCompressionLevel(gzip.BestSpeed),
		tarball.WithMediaType(layerType),
	)
	if err != nil {
		return "", fmt.Errorf("prepare layer: %w", err)
	}

	img, err := mutate.Append(base, mutate.Addendum{
		Layer: layer,
		History: v1.History{
			CreatedBy: inPlaceLayerHistory,
		},
		MediaType: layerType,
	})
	if err != nil {
		return "", fmt.Errorf("append layer: %w", err)
	}

	cfg, err := img.ConfigFile()
	if err != nil {
		return "", fmt.Errorf("read image config: %w", err)
	}
	cfg = cfg.DeepCopy()
	cfg.Config.Env = mergeImageEnv(cfg.Config.Env, req.Env)
	if req.User != "" {
		cfg.Config.User = req.User
	}
	if req.WorkingDir != "" {
		cfg.Config.WorkingDir = req.WorkingDir
	}
	if len(req.Labels) > 0 {
		if cfg.Config.Labels == nil {
			cfg.Config.Labels = map[string]string{}
		}
		maps.Copy(cfg.Config.Labels, req.Labels)
	}
	img, err = mutate.ConfigFile(img, cfg)
	if err != nil {
		return "", fmt.Errorf("set image config: %w", err)
	}

	var writeOpts []remote.Option
	if req.Progress != nil {
		// NOTICE: remote.Write closes updates when it returns, except when
		// one of its options fails to apply, which none used here does.
		// Reference: Push in
		// https://github.com/google/go-containerregistry/blob/v0.22.1/pkg/v1/remote/write.go#L761-L770
		updates := make(chan v1.Update, 16)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for update := range updates {
				req.Progress(update)
			}
		}()
		defer func() {
			<-done
		}()
		writeOpts = append(writeOpts, remote.WithProgress(updates))
	}
	if err := remote.Write(targetRef, img, c.options(ctx, writeOpts...)...); err != nil {
		return "", fmt.Errorf("push %q: %w", req.TargetRef, err)
	}
	digest, err := img.Digest()
	if err != nil {
		return "", fmt.Errorf("compute image digest: %w", err)
	}

	return digest.String(), nil
}

// pushBase returns the image a push appends to: the base image selected by
// req.Platform, or an empty OCI image for req.Platform when req.BaseRef is
// empty.
func (c *Client) pushBase(ctx context.Context, req PushRequest) (v1.Image, error) {
	if req.BaseRef == "" {
		img := mutate.MediaType(empty.Image, types.OCIManifestSchema1)
		img = mutate.ConfigMediaType(img, types.OCIConfigJSON)
		cfg, err := img.ConfigFile()
		if err != nil {
			return nil, fmt.Errorf("read empty image config: %w", err)
		}
		cfg = cfg.DeepCopy()
		cfg.OS = req.Platform.OS
		cfg.Architecture = req.Platform.Architecture
		cfg.Variant = req.Platform.Variant

		return mutate.ConfigFile(img, cfg)
	}

	baseRef, err := name.ParseReference(req.BaseRef, c.nameOpts...)
	if err != nil {
		return nil, fmt.Errorf("parse base image ref %q: %w", req.BaseRef, err)
	}
	base, err := remote.Image(baseRef, c.options(ctx, remote.WithPlatform(v1.Platform{
		OS:           req.Platform.OS,
		Architecture: req.Platform.Architecture,
		Variant:      req.Platform.Variant,
	}))...)
	if err != nil {
		return nil, fmt.Errorf("read base image %q: %w", req.BaseRef, err)
	}

	return base, nil
}

// mergeImageEnv replaces the values of variables base already sets, in
// place, and appends the new ones in name order.
func mergeImageEnv(base []string, env map[string]string) []string {
	out := make([]string, 0, len(base)+len(env))
	seen := make(map[string]struct{}, len(env))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if v, ok := env[k]; ok {
			out = append(out, k+"="+v)
			seen[k] = struct{}{}
			continue
		}
		out = append(out, kv)
	}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		if _, ok := seen[k]; !ok {
			out = append(out, k+"="+env[k])
		}
	}

	return out
}
