package envbuilder

import (
	"crypto/sha256"
	"encoding/hex"
)

// scopedKey salts key with scope so equal inputs from different scopes never
// share a buildKey, and so never share the bk-<buildKey> artifact tag.
func scopedKey(key string, scope string) string {
	if scope == "" {
		return key
	}

	sum := sha256.Sum256([]byte(key + "\x00scope=" + scope))

	return hex.EncodeToString(sum[:])
}
