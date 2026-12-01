package envbuilder

import (
	"context"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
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

func TestCraneRegistryClientRejectsUntrustedRegistryCA(t *testing.T) {
	ref, _ := newPrivateCARegistry(t)

	_, err := NewCraneRegistryClient().ResolveDigest(context.Background(), ref)

	require.ErrorContains(t, err, "certificate")
}

func TestCraneRegistryClientTrustsRegistryCAFile(t *testing.T) {
	ref, caFile := newPrivateCARegistry(t)

	client := NewCraneRegistryClient(WithRegistryCAFile(caFile))
	digest, err := client.ResolveDigest(context.Background(), ref)

	require.NoError(t, err)
	require.True(t, strings.HasPrefix(digest, "sha256:"), digest)
}

func TestCraneRegistryClientFailsWhenRegistryCAFileIsUnreadable(t *testing.T) {
	ref, _ := newPrivateCARegistry(t)

	client := NewCraneRegistryClient(WithRegistryCAFile(filepath.Join(t.TempDir(), "missing.crt")))
	_, err := client.ResolveDigest(context.Background(), ref)

	require.ErrorContains(t, err, "read registry CA file")
}
