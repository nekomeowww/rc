package registry

import (
	"context"
	"encoding/pem"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newPrivateCARegistry starts an in-memory OCI registry behind TLS signed by
// a CA the system pool does not trust, pushes one image to it, and returns
// the image reference plus a PEM file holding that CA.
func newPrivateCARegistry(t *testing.T) (string, string) {
	t.Helper()

	server := httptest.NewTLSServer(registry.New())
	t.Cleanup(server.Close)

	host := strings.TrimPrefix(server.URL, "https://")
	ref := host + "/rc/base:latest"

	img, err := random.Image(64, 1)
	require.NoError(t, err)
	parsed, err := name.ParseReference(ref)
	require.NoError(t, err)
	require.NoError(t, remote.Write(parsed, img, remote.WithTransport(server.Client().Transport)))

	caFile := filepath.Join(t.TempDir(), "ca.crt")
	caPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: server.Certificate().Raw,
	})
	require.NoError(t, os.WriteFile(caFile, caPEM, 0o600))

	return ref, caFile
}

func TestClientCA(t *testing.T) {
	t.Run("rejects an untrusted registry CA", func(t *testing.T) {
		ref, _ := newPrivateCARegistry(t)

		_, err := New().ResolveDigest(context.Background(), ref)

		require.ErrorContains(t, err, "certificate")
	})

	t.Run("trusts the registry CA file", func(t *testing.T) {
		ref, caFile := newPrivateCARegistry(t)

		client := New(WithCAFile(caFile))
		digest, err := client.ResolveDigest(context.Background(), ref)

		require.NoError(t, err)
		require.True(t, strings.HasPrefix(digest, "sha256:"), digest)
	})

	t.Run("fails when the registry CA file is unreadable", func(t *testing.T) {
		ref, _ := newPrivateCARegistry(t)

		client := New(WithCAFile(filepath.Join(t.TempDir(), "missing.crt")))
		_, err := client.ResolveDigest(context.Background(), ref)

		require.ErrorContains(t, err, "read registry CA file")
	})
}

func TestPullLayer(t *testing.T) {
	t.Parallel()

	t.Run("picks the layer of the media type", func(t *testing.T) {
		t.Parallel()

		const featureType types.MediaType = "application/vnd.devcontainers.layer.v1+tar"
		host := newTestRegistry(t)
		ref := host + "/features/go:1"
		other := static.NewLayer([]byte("other"), types.OCILayer)
		feature := static.NewLayer([]byte("feature tar"), featureType)
		img, err := mutate.AppendLayers(mutate.MediaType(empty.Image, types.OCIManifestSchema1), other, feature)
		require.NoError(t, err)
		parsed, err := name.ParseReference(ref)
		require.NoError(t, err)
		require.NoError(t, remote.Write(parsed, img))

		layer, err := New(WithInsecure()).PullLayer(context.Background(), ref, featureType)
		require.NoError(t, err)

		want, err := feature.Digest()
		require.NoError(t, err)
		got, err := layer.Digest()
		require.NoError(t, err)
		assert.Equal(t, want, got)
		rc, err := layer.Compressed()
		require.NoError(t, err)
		data, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		assert.Equal(t, "feature tar", string(data))
	})
}

func TestPinDigest(t *testing.T) {
	t.Parallel()

	const digest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

	t.Run("replaces the tag or digest of a ref", func(t *testing.T) {
		t.Parallel()

		for _, ref := range []string{
			"registry.example.com/rc/base:1",
			"registry.example.com/rc/base@sha256:2222222222222222222222222222222222222222222222222222222222222222",
			"registry.example.com/rc/base",
		} {
			pinned, err := PinDigest(ref, digest)
			require.NoError(t, err)
			assert.Equal(t, "registry.example.com/rc/base@"+digest, pinned, ref)
		}
	})

	t.Run("keeps a registry port", func(t *testing.T) {
		t.Parallel()

		pinned, err := PinDigest("localhost:5000/rc/base:1", digest)
		require.NoError(t, err)
		assert.Equal(t, "localhost:5000/rc/base@"+digest, pinned)
	})

	t.Run("rejects an invalid digest", func(t *testing.T) {
		t.Parallel()

		_, err := PinDigest("registry.example.com/rc/base:1", "sha256:nope")
		require.Error(t, err)
	})
}

func TestDockerConfigKeychain(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{
		"auths": {
			"registry.example.com": {
				"auth": "dXNlcjpzZWNyZXQ="
			}
		}
	}`), 0o600))
	keychain := dockerConfigKeychain{
		dir: dir,
	}

	t.Run("resolves the credentials of a registry", func(t *testing.T) {
		t.Parallel()

		repo, err := name.NewRepository("registry.example.com/rc/envs/app")
		require.NoError(t, err)
		auth, err := keychain.Resolve(repo)
		require.NoError(t, err)
		cfg, err := auth.Authorization()
		require.NoError(t, err)
		assert.Equal(t, "user", cfg.Username)
		assert.Equal(t, "secret", cfg.Password)
	})

	t.Run("is anonymous for other registries", func(t *testing.T) {
		t.Parallel()

		repo, err := name.NewRepository("other.example.com/rc/envs/app")
		require.NoError(t, err)
		auth, err := keychain.Resolve(repo)
		require.NoError(t, err)
		assert.Equal(t, authn.Anonymous, auth)
	})
}
