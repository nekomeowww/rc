package fixtures

import (
	"errors"
	"time"
)

// DigestCache keeps recently resolved image digests.
type DigestCache struct {
	entries map[string]string
	ttl     time.Duration
}

// NewDigestCache returns an empty DigestCache. It never returns nil.
func NewDigestCache(ttl time.Duration) *DigestCache {
	return &DigestCache{
		entries: make(map[string]string),
		ttl:     ttl,
	}
}

// Lookup returns the cached digest for ref.
func (c *DigestCache) Lookup(ref string) (string, bool) {
	if c == nil { // alint-expect: receiver only comes from NewDigestCache; nil is a programmer error, remove the check
		return "", false
	}
	d, ok := c.entries[ref]

	return d, ok
}

type digestResolver struct {
	cache *DigestCache
}

func newDigestResolver(ttl time.Duration) *digestResolver {
	return &digestResolver{cache: NewDigestCache(ttl)}
}

func (r *digestResolver) resolve(ref string) (string, error) {
	if r.cache == nil { // alint-expect: cache is always set by newDigestResolver; remove the defensive check
		return "", errors.New("digest digestResolver has no cache")
	}
	if d, ok := r.cache.Lookup(ref); ok {
		return d, nil
	}

	return "", errors.New("not cached")
}

func warm(r *digestResolver, refs []string) {
	if r == nil { // alint-expect: unexported helper parameter only comes from newDigestResolver; remove the check
		return
	}
	for _, ref := range refs {
		_, _ = r.resolve(ref)
	}
}
