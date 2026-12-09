/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package sshproto

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestLoadOrGenerateHostKey(t *testing.T) {
	t.Parallel()

	t.Run("generates an ephemeral Ed25519 signer when path is empty", func(t *testing.T) {
		t.Parallel()

		signer, ephemeral, err := LoadOrGenerateHostKey("")
		require.NoError(t, err)
		assert.True(t, ephemeral)
		require.NotNil(t, signer)
		assert.Equal(t, ssh.KeyAlgoED25519, signer.PublicKey().Type())
	})

	t.Run("loads a PEM-encoded key from disk", func(t *testing.T) {
		t.Parallel()

		_, priv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		block, err := ssh.MarshalPrivateKey(priv, "")
		require.NoError(t, err)

		keyPath := filepath.Join(t.TempDir(), "host_ed25519")
		require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600))

		signer, ephemeral, err := LoadOrGenerateHostKey(keyPath)
		require.NoError(t, err)
		assert.False(t, ephemeral)
		require.NotNil(t, signer)
	})
}

func TestAuthorizedKeysParsingAndMatching(t *testing.T) {
	t.Parallel()

	good, err := GenerateEd25519Signer()
	require.NoError(t, err)
	other, err := GenerateEd25519Signer()
	require.NoError(t, err)

	authorized := ParseAuthorizedKeys([]string{
		"\n# comment line\nnot-a-valid-key\n" + string(ssh.MarshalAuthorizedKey(good.PublicKey())),
	})
	require.Len(t, authorized, 1)

	assert.True(t, MatchAuthorizedKey(good.PublicKey(), authorized))
	assert.False(t, MatchAuthorizedKey(other.PublicKey(), authorized))
	assert.False(t, MatchAuthorizedKey(nil, authorized))
	assert.False(t, MatchAuthorizedKey(good.PublicKey(), nil))
}
