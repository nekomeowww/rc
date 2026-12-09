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

// Package sshproto holds shared wire constants and OpenSSH host/authorized-key
// helpers used by both the Data Plane Gateway and the in-Pod SSH server.
package sshproto

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/crypto/ssh"
)

const (
	// DefaultPort is the default in-Pod TCP port for the mTLS SSH Data Plane listener.
	DefaultPort = 2222
	// ProtocolALPN is the dedicated TLS ALPN identifier for the mTLS SSH Data Plane.
	ProtocolALPN = "rc-ssh-v1"
)

// ErrUnauthorized is returned when SSH client authentication fails.
var ErrUnauthorized = errors.New("ssh authentication failed")

// GenerateEd25519Signer generates a fresh Ed25519 SSH host signer using
// crypto/rand.Reader.
func GenerateEd25519Signer() (ssh.Signer, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate Ed25519 host key: %w", err)
	}

	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("create SSH signer from Ed25519 key: %w", err)
	}

	return signer, nil
}

// LoadOrGenerateHostKey loads a PEM-encoded SSH private key from path, or
// generates an ephemeral Ed25519 key when path is empty. The boolean reports
// whether an ephemeral key was generated.
func LoadOrGenerateHostKey(path string) (ssh.Signer, bool, error) {
	if strings.TrimSpace(path) == "" {
		signer, err := GenerateEd25519Signer()
		if err != nil {
			return nil, false, err
		}

		return signer, true, nil
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false, fmt.Errorf("read SSH host key %s: %w", path, err)
	}

	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, false, fmt.Errorf("parse SSH host key %s: %w", path, err)
	}

	return signer, false, nil
}

// ParseAuthorizedKeys parses valid OpenSSH authorized_keys entries, skipping
// blank lines, '#' comments, and malformed lines.
func ParseAuthorizedKeys(entries []string) []ssh.PublicKey {
	var keys []ssh.PublicKey

	for _, entry := range entries {
		for line := range strings.SplitSeq(entry, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}

			pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(trimmed))
			if err != nil {
				continue
			}

			keys = append(keys, pub)
		}
	}

	return keys
}

// MatchAuthorizedKey checks whether candidate matches any key in allowed using
// constant-time comparison across all keys without early exit.
func MatchAuthorizedKey(candidate ssh.PublicKey, allowed []ssh.PublicKey) bool {
	if candidate == nil || len(allowed) == 0 {
		return false
	}

	candBytes := candidate.Marshal()
	candType := candidate.Type()
	matched := 0

	for _, key := range allowed {
		if key == nil {
			continue
		}

		eq := subtle.ConstantTimeCompare(candBytes, key.Marshal())
		if key.Type() == candType {
			matched |= eq
		}
	}

	return matched == 1
}
