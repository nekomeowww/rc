// Package registry reads from and pushes to OCI registries with
// github.com/google/go-containerregistry: resolving and pinning image
// digests, reading image labels, pulling one layer of an artifact such as
// a Dev Container Feature, and appending a layer to a base image.
package registry

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/docker/cli/cli/config"
	"github.com/docker/cli/cli/config/configfile"
	configtypes "github.com/docker/cli/cli/config/types"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/samber/lo"
)

// options holds what Options set; New turns it into a Client.
type options struct {
	insecure        bool
	dockerConfigDir string
	caFile          string
}

// Option configures a Client.
type Option func(*options)

// WithInsecure allows plain HTTP registry connections (for local/test registries).
func WithInsecure() Option {
	return func(o *options) {
		o.insecure = true
	}
}

// WithDockerConfigDir authenticates with the credentials of the Docker
// config.json in dir instead of authn.DefaultKeychain.
func WithDockerConfigDir(dir string) Option {
	return func(o *options) {
		o.dockerConfigDir = dir
	}
}

// WithCAFile trusts the PEM CA certificates in caFile, in addition to
// the system pool, for registry TLS connections.
func WithCAFile(caFile string) Option {
	return func(o *options) {
		o.caFile = caFile
	}
}

// Client reads from and pushes to OCI registries. Its authentication and
// transport are fixed when New builds it; it is safe for concurrent use.
type Client struct {
	// nameOpts parse every reference the Client is given.
	nameOpts []name.Option
	// keychain and transport authenticate and carry every request.
	keychain  authn.Keychain
	transport http.RoundTripper
	// puller reads with keychain and transport and reuses the token of a
	// repository across reads.
	puller *remote.Puller
}

// New returns a Client that authenticates with authn.DefaultKeychain and
// trusts the system CA pool unless opts say otherwise. It fails when the
// Docker config or the CA file cannot be read.
func New(opts ...Option) (*Client, error) {
	var optsItem options

	for _, opt := range opts {
		if opt != nil {
			opt(&optsItem)
		}
	}

	var nameOpts []name.Option
	if optsItem.insecure {
		nameOpts = append(nameOpts, name.Insecure)
	}

	var keychain authn.Keychain = authn.DefaultKeychain

	if optsItem.dockerConfigDir != "" {
		cf, err := config.Load(optsItem.dockerConfigDir)
		if err != nil {
			return nil, fmt.Errorf("load Docker config from %s: %w", optsItem.dockerConfigDir, err)
		}

		keychain = dockerConfigKeychain{
			config: cf,
		}
	}

	roundTripper := remote.DefaultTransport

	if optsItem.caFile != "" {
		caTransport, err := newCATransport(optsItem.caFile)
		if err != nil {
			return nil, err
		}

		roundTripper = caTransport
	}

	puller, err := remote.NewPuller(
		remote.WithAuthFromKeychain(keychain),
		remote.WithTransport(roundTripper),
	)
	if err != nil {
		return nil, fmt.Errorf("create registry puller: %w", err)
	}

	return &Client{
		nameOpts:  nameOpts,
		keychain:  keychain,
		transport: roundTripper,
		puller:    puller,
	}, nil
}

// newCATransport returns remote.DefaultTransport trusting the
// certificates in caFile as well as the system pool.
//
// NOTICE: go-containerregistry has no option for extra CAs, only
// remote.WithTransport, so the CA pool is built here with crypto/x509.
func newCATransport(caFile string) (*http.Transport, error) {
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

// Head executes an OCI HEAD request against ref and returns its digest if present.
func (c *Client) Head(ctx context.Context, ref string) (string, bool, error) {
	parsed, err := name.ParseReference(ref, c.nameOpts...)
	if err != nil {
		return "", false, fmt.Errorf("parse image ref %q: %w", ref, err)
	}

	desc, err := c.puller.Head(ctx, parsed)
	if isNotFound(err) {
		return "", false, nil
	}

	if err != nil {
		return "", false, fmt.Errorf("registry HEAD %q: %w", ref, err)
	}

	return desc.Digest.String(), true, nil
}

// ResolveDigest resolves ref to its canonical manifest digest via OCI HEAD/GET.
func (c *Client) ResolveDigest(ctx context.Context, ref string) (string, error) {
	parsed, err := name.ParseReference(ref, c.nameOpts...)
	if err != nil {
		return "", fmt.Errorf("parse image ref %q: %w", ref, err)
	}

	if d, ok := parsed.(name.Digest); ok {
		return d.DigestStr(), nil
	}

	desc, err := c.puller.Head(ctx, parsed)
	if err != nil {
		return "", fmt.Errorf("resolve digest for %q: %w", ref, err)
	}

	return desc.Digest.String(), nil
}

// FetchImageLabels returns the labels in the config of the image at ref.
func (c *Client) FetchImageLabels(ctx context.Context, ref string) (map[string]string, error) {
	parsed, err := name.ParseReference(ref, c.nameOpts...)
	if err != nil {
		return nil, fmt.Errorf("parse image ref %q: %w", ref, err)
	}

	desc, err := c.puller.Get(ctx, parsed)
	if err != nil {
		return nil, fmt.Errorf("read image %q: %w", ref, err)
	}

	img, err := desc.Image()
	if err != nil {
		return nil, fmt.Errorf("read image %q: %w", ref, err)
	}

	cfg, err := img.ConfigFile()
	if err != nil {
		return nil, fmt.Errorf("read config of %q: %w", ref, err)
	}

	return cfg.Config.Labels, nil
}

// PullLayer returns the layer of the OCI artifact at ref whose media type
// is mediaType, or its first layer when none has that type. The layer is
// fetched when it is read, and reading it to the end fails when its content
// does not match its digest.
func (c *Client) PullLayer(ctx context.Context, ref string, mediaType types.MediaType) (v1.Layer, error) {
	parsed, err := name.ParseReference(ref, c.nameOpts...)
	if err != nil {
		return nil, fmt.Errorf("parse ref %q: %w", ref, err)
	}

	desc, err := c.puller.Get(ctx, parsed)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest %q: %w", ref, err)
	}
	// The manifest is parsed on its own rather than through desc.Image,
	// which also reads the config: artifacts such as Dev Container Features
	// have a config that is not an image config.
	manifest, err := v1.ParseManifest(bytes.NewReader(desc.Manifest))
	if err != nil {
		return nil, fmt.Errorf("decode manifest %q: %w", ref, err)
	}

	if len(manifest.Layers) == 0 {
		return nil, fmt.Errorf("manifest %q contains no layers", ref)
	}

	selected := lo.FindOrElse(manifest.Layers, manifest.Layers[0], func(layer v1.Descriptor) bool {
		return layer.MediaType == mediaType
	})

	layer, err := c.puller.Layer(ctx, parsed.Context().Digest(selected.Digest.String()))
	if err != nil {
		return nil, fmt.Errorf("fetch layer %s of %q: %w", selected.Digest, ref, err)
	}

	return layer, nil
}

// isNotFound reports whether err is a registry response saying the
// manifest or repository does not exist.
func isNotFound(err error) bool {
	tErr, ok := errors.AsType[*transport.Error](err)
	if !ok {
		return false
	}

	if tErr.StatusCode == http.StatusNotFound {
		return true
	}

	return lo.ContainsBy(tErr.Errors, func(diag transport.Diagnostic) bool {
		return diag.Code == transport.ManifestUnknownErrorCode || diag.Code == transport.NameUnknownErrorCode
	})
}

// PinDigest returns the repository of ref, an image reference, pinned to
// digest, as <registry>/<repository>@<digest>. A tag or digest ref already
// holds is replaced.
func PinDigest(ref, digest string) (string, error) {
	parsed, err := name.ParseReference(ref)
	if err != nil {
		return "", fmt.Errorf("parse image ref %q: %w", ref, err)
	}

	pinned, err := name.NewDigest(parsed.Context().Name() + "@" + digest)
	if err != nil {
		return "", fmt.Errorf("pin %q to %q: %w", ref, digest, err)
	}

	return pinned.String(), nil
}

// dockerConfigKeychain resolves credentials from a loaded Docker
// config.json, including its credential helpers. authn.DefaultKeychain
// finds config.json through $HOME and the DOCKER_CONFIG environment
// variable, so pointing it at another directory would mean changing the
// process environment.
type dockerConfigKeychain struct {
	config *configfile.ConfigFile
}

// Resolve returns the credentials config.json holds for target, or
// authn.Anonymous when it holds none.
// Source: the key lookup of defaultKeychain.ResolveContext in
// https://github.com/google/go-containerregistry/blob/v0.22.1/pkg/authn/keychain.go#L151-L185
func (k dockerConfigKeychain) Resolve(target authn.Resource) (authn.Authenticator, error) {
	for _, key := range []string{
		target.String(),
		target.RegistryStr(),
	} {
		if key == name.DefaultRegistry {
			key = authn.DefaultAuthKey
		}

		cfg, err := k.config.GetAuthConfig(key)
		if err != nil {
			return nil, fmt.Errorf("get auth config: %w", err)
		}
		// GetAuthConfig sets ServerAddress even when it finds nothing.
		cfg.ServerAddress = ""
		if cfg == (configtypes.AuthConfig{}) {
			continue
		}

		return authn.FromConfig(authn.AuthConfig{
			Username:      cfg.Username,
			Password:      cfg.Password,
			Auth:          cfg.Auth,
			IdentityToken: cfg.IdentityToken,
			RegistryToken: cfg.RegistryToken,
		}), nil
	}

	return authn.Anonymous, nil
}
