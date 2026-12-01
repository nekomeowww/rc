package envbuilder

import (
	"crypto/sha256"
	"encoding/hex"
)

// cacheScopeKeyLength bounds the scope key so tags and cache mount IDs stay
// short whatever the scope looks like.
const cacheScopeKeyLength = 16

// CacheScopeKey returns the bounded, character-safe key derived from scope
// that names its tags and cache mounts, or "" when scope is empty.
func CacheScopeKey(scope string) string {
	if scope == "" {
		return ""
	}

	sum := sha256.Sum256([]byte(scope))

	return hex.EncodeToString(sum[:])[:cacheScopeKeyLength]
}

// scopedKey salts key with scope so equal inputs from different scopes never
// share a buildKey, and so never share the bk-<buildKey> artifact tag.
func scopedKey(key string, scope string) string {
	if scope == "" {
		return key
	}

	sum := sha256.Sum256([]byte(key + "\x00scope=" + scope))

	return hex.EncodeToString(sum[:])
}

// scopedCacheRef tags a registry cache repository per scope.
func scopedCacheRef(ref string, scope string) string {
	if scope == "" {
		return ref
	}

	return ref + ":scope-" + CacheScopeKey(scope)
}

// scopedMountKey suffixes the platform key of persistent cache mount IDs.
func scopedMountKey(platKey string, scope string) string {
	if scope == "" {
		return platKey
	}

	return platKey + "-" + CacheScopeKey(scope)
}
