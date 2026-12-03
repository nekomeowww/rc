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
	configtypes "github.com/docker/cli/cli/config/types"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// Client reads from and pushes to OCI registries with
// github.com/google/go-containerregistry.
type Client struct {
	nameOpts   []name.Option
	remoteOpts []remote.Option
	keychain   authn.Keychain
	// optErr records an option that could not be applied, such as an
	// unreadable CA file, so every registry call fails instead of silently
	// falling back to the system trust store.
	optErr error
}

// Option configures a Client.
type Option func(*Client)

// WithInsecure allows plain HTTP registry connections (for local/test registries).
func WithInsecure() Option {
	return func(c *Client) {
		c.nameOpts = append(c.nameOpts, name.Insecure)
	}
}

// WithDockerConfigDir authenticates with the credentials of the Docker
// config.json in dir instead of authn.DefaultKeychain.
func WithDockerConfigDir(dir string) Option {
	return func(c *Client) {
		c.keychain = dockerConfigKeychain{
			dir: dir,
		}
	}
}

// WithCAFile trusts the PEM CA certificates in caFile, in addition to
// the system pool, for registry TLS connections.
func WithCAFile(caFile string) Option {
	return func(c *Client) {
		caTransport, err := newRegistryCATransport(caFile)
		if err != nil {
			c.optErr = err
			return
		}
		c.remoteOpts = append(c.remoteOpts, remote.WithTransport(caTransport))
	}
}

// newRegistryCATransport returns remote.DefaultTransport trusting the
// certificates in caFile as well as the system pool.
//
// NOTICE: go-containerregistry has no option for extra CAs, only
// remote.WithTransport, so the CA pool is built here with crypto/x509.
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

// New constructs a Client that authenticates with authn.DefaultKeychain
// unless an option says otherwise.
func New(opts ...Option) *Client {
	c := &Client{
		keychain: authn.DefaultKeychain,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// options returns the remote options of a call made with ctx.
func (c *Client) options(ctx context.Context, extra ...remote.Option) []remote.Option {
	opts := []remote.Option{
		remote.WithContext(ctx),
		remote.WithAuthFromKeychain(c.keychain),
	}
	opts = append(opts, c.remoteOpts...)

	return append(opts, extra...)
}

// Head executes an OCI HEAD request against ref and returns its digest if present.
func (c *Client) Head(ctx context.Context, ref string) (string, bool, error) {
	if c.optErr != nil {
		return "", false, c.optErr
	}
	parsed, err := name.ParseReference(ref, c.nameOpts...)
	if err != nil {
		return "", false, fmt.Errorf("parse image ref %q: %w", ref, err)
	}

	desc, err := remote.Head(parsed, c.options(ctx)...)
	if err != nil {
		if isRegistryNotFound(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("registry HEAD %q: %w", ref, err)
	}
	return desc.Digest.String(), true, nil
}

// ResolveDigest resolves ref to its canonical manifest digest via OCI HEAD/GET.
func (c *Client) ResolveDigest(ctx context.Context, ref string) (string, error) {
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

	desc, err := remote.Head(parsed, c.options(ctx)...)
	if err != nil {
		return "", fmt.Errorf("resolve digest for %q: %w", ref, err)
	}
	return desc.Digest.String(), nil
}

// ImageLabels returns the labels in the config of the image at ref.
func (c *Client) ImageLabels(ctx context.Context, ref string) (map[string]string, error) {
	if c.optErr != nil {
		return nil, c.optErr
	}
	parsed, err := name.ParseReference(ref, c.nameOpts...)
	if err != nil {
		return nil, fmt.Errorf("parse image ref %q: %w", ref, err)
	}
	img, err := remote.Image(parsed, c.options(ctx)...)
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
	if c.optErr != nil {
		return nil, c.optErr
	}
	parsed, err := name.ParseReference(ref, c.nameOpts...)
	if err != nil {
		return nil, fmt.Errorf("parse ref %q: %w", ref, err)
	}

	opts := c.options(ctx)
	desc, err := remote.Get(parsed, opts...)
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

	selected := manifest.Layers[0]
	for _, layer := range manifest.Layers {
		if layer.MediaType == mediaType {
			selected = layer
			break
		}
	}

	layer, err := remote.Layer(parsed.Context().Digest(selected.Digest.String()), opts...)
	if err != nil {
		return nil, fmt.Errorf("fetch layer %s of %q: %w", selected.Digest, ref, err)
	}

	return layer, nil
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

// dockerConfigKeychain resolves credentials from the Docker config.json in
// dir, including its credential helpers. authn.DefaultKeychain finds
// config.json through $HOME and the DOCKER_CONFIG environment variable, so
// pointing it at dir would mean changing the process environment.
type dockerConfigKeychain struct {
	dir string
}

// Resolve returns the credentials config.json holds for target, or
// authn.Anonymous when it holds none.
// Source: the key lookup of defaultKeychain.ResolveContext in
// https://github.com/google/go-containerregistry/blob/v0.22.1/pkg/authn/keychain.go#L151-L185
func (k dockerConfigKeychain) Resolve(target authn.Resource) (authn.Authenticator, error) {
	cf, err := config.Load(k.dir)
	if err != nil {
		return nil, fmt.Errorf("load Docker config from %s: %w", k.dir, err)
	}

	for _, key := range []string{
		target.String(),
		target.RegistryStr(),
	} {
		if key == name.DefaultRegistry {
			key = authn.DefaultAuthKey
		}
		cfg, err := cf.GetAuthConfig(key)
		if err != nil {
			return nil, err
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
