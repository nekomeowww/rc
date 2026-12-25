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

package devices

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// TokenBytes is the size of a generated bearer token before hex encoding.
const TokenBytes = 24

// GenerateRandomHex returns numBytes random bytes from crypto/rand, hex encoded. It
// makes bearer tokens and warm replica name suffixes.
func GenerateRandomHex(numBytes int) (string, error) {
	raw := make([]byte, numBytes)

	_, err := rand.Read(raw)
	if err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}

	return hex.EncodeToString(raw), nil
}
