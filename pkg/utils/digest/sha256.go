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

// Package digest provides deterministic SHA-256 hashing helpers over
// canonical JSON encodings.
package digest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const sha256HexLength = sha256.Size * 2

// SHA256JSON marshals v as deterministic JSON (Go's encoding/json sorts map
// keys) and returns its raw SHA-256 digest.
func SHA256JSON(v any) ([sha256.Size]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return [sha256.Size]byte{}, fmt.Errorf("marshal canonical JSON: %w", err)
	}

	return sha256.Sum256(data), nil
}

// SHA256JSONHex returns the full 64-character lowercase hex SHA-256 digest of
// v's canonical JSON encoding.
func SHA256JSONHex(v any) (string, error) {
	sum, err := SHA256JSON(v)
	if err != nil {
		return "", err
	}

	return hex.EncodeToString(sum[:]), nil
}

// SHA256JSONHexPrefix returns the first hexLen lowercase hex characters of v's
// canonical JSON SHA-256 digest, encoding only the required prefix bytes so
// callers do not allocate or retain the full 64-byte hex string.
func SHA256JSONHexPrefix(v any, hexLen int) (string, error) {
	if hexLen <= 0 {
		return "", nil
	}

	sum, err := SHA256JSON(v)
	if err != nil {
		return "", err
	}

	if hexLen >= sha256HexLength {
		return hex.EncodeToString(sum[:]), nil
	}

	nBytes := (hexLen + 1) / 2

	encoded := hex.EncodeToString(sum[:nBytes])
	if len(encoded) == hexLen {
		return encoded, nil
	}

	return strings.Clone(encoded[:hexLen]), nil
}
