package envbuilder

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

const (
	// DevContainerFeatureMediaType is the OCI layer media type for Dev Container Feature tarballs.
	DevContainerFeatureMediaType = "application/vnd.devcontainers.layer.v1+tar"
)

// RegistryClient abstracts OCI registry operations needed by envbuilder so
// production code uses go-containerregistry while unit tests can inject fakes.
type RegistryClient interface {
	// Head checks whether ref exists in the registry and returns its manifest
	// digest (sha256:...) and found=true on hit, or ("", false, nil) on 404.
	Head(ctx context.Context, ref string) (digest string, found bool, err error)

	// ResolveDigest resolves an OCI image reference (tag or digest) to its
	// canonical manifest digest (sha256:...).
	ResolveDigest(ctx context.Context, ref string) (string, error)

	// PullFeatureBlob fetches the Dev Container Feature tar blob and its digest
	// for an OCI feature reference (e.g. ghcr.io/devcontainers/features/go:1).
	PullFeatureBlob(ctx context.Context, ref string) (digest string, blob []byte, err error)
	// ImageLabels returns the labels in the config of the image at ref.
	ImageLabels(ctx context.Context, ref string) (map[string]string, error)
}

// CraneRegistryClient implements RegistryClient using github.com/google/go-containerregistry.
type CraneRegistryClient struct {
	nameOpts   []name.Option
	remoteOpts []remote.Option
	// optErr records an option that could not be applied, such as an
	// unreadable CA file, so every registry call fails instead of silently
	// falling back to the system trust store.
	optErr error
}

// CraneOption configures a CraneRegistryClient.
type CraneOption func(*CraneRegistryClient)

// WithInsecureRegistry allows plain HTTP registry connections (for local/test registries).
func WithInsecureRegistry() CraneOption {
	return func(c *CraneRegistryClient) {
		c.nameOpts = append(c.nameOpts, name.Insecure)
	}
}

// WithRegistryCAFile trusts the PEM CA certificates in caFile, in addition to
// the system pool, for registry TLS connections.
func WithRegistryCAFile(caFile string) CraneOption {
	return func(c *CraneRegistryClient) {
		caTransport, err := newRegistryCATransport(caFile)
		if err != nil {
			c.optErr = err
			return
		}
		c.remoteOpts = append(c.remoteOpts, remote.WithTransport(caTransport))
	}
}

func newRegistryCATransport(caFile string) (*http.Transport, error) {
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read registry CA file %q: %w", caFile, err)
	}

	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("registry CA file %q holds no PEM certificates", caFile)
	}

	base, ok := remote.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("go-containerregistry default transport is not an *http.Transport")
	}
	caTransport := base.Clone()
	caTransport.TLSClientConfig = &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
	}

	return caTransport, nil
}

// WithRemoteOptions appends custom go-containerregistry remote options (such as
// custom auth keychains or HTTP transports).
func WithRemoteOptions(opts ...remote.Option) CraneOption {
	return func(c *CraneRegistryClient) {
		c.remoteOpts = append(c.remoteOpts, opts...)
	}
}

// NewCraneRegistryClient constructs a RegistryClient backed by go-containerregistry
// using authn.DefaultKeychain unless overridden via WithRemoteOptions.
func NewCraneRegistryClient(opts ...CraneOption) *CraneRegistryClient {
	c := &CraneRegistryClient{
		remoteOpts: []remote.Option{
			remote.WithAuthFromKeychain(authn.DefaultKeychain),
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// Head executes an OCI HEAD request against ref and returns its digest if present.
func (c *CraneRegistryClient) Head(ctx context.Context, ref string) (string, bool, error) {
	if c.optErr != nil {
		return "", false, c.optErr
	}
	parsed, err := name.ParseReference(ref, c.nameOpts...)
	if err != nil {
		return "", false, fmt.Errorf("parse image ref %q: %w", ref, err)
	}

	opts := append([]remote.Option{remote.WithContext(ctx)}, c.remoteOpts...)
	desc, err := remote.Head(parsed, opts...)
	if err != nil {
		if isRegistryNotFound(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("registry HEAD %q: %w", ref, err)
	}
	return desc.Digest.String(), true, nil
}

// ResolveDigest resolves ref to its canonical manifest digest via OCI HEAD/GET.
func (c *CraneRegistryClient) ResolveDigest(ctx context.Context, ref string) (string, error) {
	if c.optErr != nil {
		return "", c.optErr
	}
	parsed, err := name.ParseReference(ref, c.nameOpts...)
	if err != nil {
		return "", fmt.Errorf("parse image ref %q: %w", ref, err)
	}
	if d, ok := parsed.(name.Digest); ok {
		return d.DigestStr(), nil
	}

	opts := append([]remote.Option{remote.WithContext(ctx)}, c.remoteOpts...)
	desc, err := remote.Head(parsed, opts...)
	if err != nil {
		return "", fmt.Errorf("resolve digest for %q: %w", ref, err)
	}
	return desc.Digest.String(), nil
}

// ImageLabels returns the labels in the config of the image at ref.
func (c *CraneRegistryClient) ImageLabels(ctx context.Context, ref string) (map[string]string, error) {
	if c.optErr != nil {
		return nil, c.optErr
	}
	parsed, err := name.ParseReference(ref, c.nameOpts...)
	if err != nil {
		return nil, fmt.Errorf("parse image ref %q: %w", ref, err)
	}
	opts := append([]remote.Option{remote.WithContext(ctx)}, c.remoteOpts...)
	img, err := remote.Image(parsed, opts...)
	if err != nil {
		return nil, fmt.Errorf("read image %q: %w", ref, err)
	}
	cfg, err := img.ConfigFile()
	if err != nil {
		return nil, fmt.Errorf("read config of %q: %w", ref, err)
	}

	return cfg.Config.Labels, nil
}

// PullFeatureBlob pulls a Dev Container Feature OCI artifact and returns the
// raw tar layer bytes (without assuming gzip compression) and the layer digest.
func (c *CraneRegistryClient) PullFeatureBlob(
	ctx context.Context,
	ref string,
) (string, []byte, error) {
	if c.optErr != nil {
		return "", nil, c.optErr
	}
	parsed, err := name.ParseReference(ref, c.nameOpts...)
	if err != nil {
		return "", nil, fmt.Errorf("parse feature ref %q: %w", ref, err)
	}

	opts := append([]remote.Option{remote.WithContext(ctx)}, c.remoteOpts...)
	desc, err := remote.Get(parsed, opts...)
	if err != nil {
		return "", nil, fmt.Errorf("fetch feature manifest %q: %w", ref, err)
	}

	// Dev Container Features use a custom OCI config media type
	// (application/vnd.devcontainers) and a single tar layer
	// (application/vnd.devcontainers.layer.v1+tar). Parse the raw manifest so
	// we do not fail on non-standard config media types.
	var manifest v1.Manifest
	if err := json.Unmarshal(desc.Manifest, &manifest); err != nil {
		return "", nil, fmt.Errorf("decode feature manifest %q: %w", ref, err)
	}
	if len(manifest.Layers) == 0 {
		return "", nil, fmt.Errorf("feature manifest %q contains no layers", ref)
	}

	selected := manifest.Layers[0]
	for _, layerDesc := range manifest.Layers {
		if string(layerDesc.MediaType) == DevContainerFeatureMediaType {
			selected = layerDesc
			break
		}
	}

	layerRef := parsed.Context().Digest(selected.Digest.String())
	layer, err := remote.Layer(layerRef, opts...)
	if err != nil {
		return "", nil, fmt.Errorf("fetch feature layer %q (%s): %w", ref, selected.Digest, err)
	}

	// Compressed() returns the exact raw blob bytes as stored in the registry,
	// which is critical because Dev Container Feature blobs are uncompressed
	// POSIX tar despite having ".tgz" title annotations.
	rc, err := layer.Compressed()
	if err != nil {
		return "", nil, fmt.Errorf("open feature layer stream %q: %w", ref, err)
	}
	defer func() { _ = rc.Close() }()

	blob, err := io.ReadAll(rc)
	if err != nil {
		return "", nil, fmt.Errorf("read feature layer blob %q: %w", ref, err)
	}

	return selected.Digest.String(), blob, nil
}

func isRegistryNotFound(err error) bool {
	if tErr, ok := errors.AsType[*transport.Error](err); ok {
		if tErr.StatusCode == http.StatusNotFound {
			return true
		}
		for _, diag := range tErr.Errors {
			if diag.Code == transport.ManifestUnknownErrorCode ||
				diag.Code == transport.NameUnknownErrorCode {
				return true
			}
		}
	}
	return false
}

// canonicalDigestRef builds a digest-pinned image reference "<repo>@<digest>".
func canonicalDigestRef(repo, digest string) string {
	repo = strings.TrimSpace(repo)
	digest = strings.TrimSpace(digest)
	if idx := strings.Index(repo, "@"); idx != -1 {
		repo = repo[:idx]
	}
	return repo + "@" + digest
}

// stripTagAndDigest returns the repository portion of an OCI reference.
func stripTagAndDigest(ref string) string {
	ref = strings.TrimSpace(ref)
	if idx := strings.Index(ref, "@"); idx != -1 {
		ref = ref[:idx]
	}
	lastSlash := strings.LastIndex(ref, "/")
	lastColon := strings.LastIndex(ref, ":")
	if lastColon > lastSlash {
		ref = ref[:lastColon]
	}
	return ref
}
