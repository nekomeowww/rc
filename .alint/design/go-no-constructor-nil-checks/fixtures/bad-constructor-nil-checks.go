package fixtures

import (
	"errors"
	"time"
)

// Cache keeps recently resolved image digests.
type Cache struct {
	entries map[string]string
	ttl     time.Duration
}

// NewCache returns an empty Cache. It never returns nil.
func NewCache(ttl time.Duration) *Cache {
	return &Cache{
		entries: make(map[string]string),
		ttl:     ttl,
	}
}

// Lookup returns the cached digest for ref.
func (c *Cache) Lookup(ref string) (string, bool) {
	if c == nil { // alint-expect: receiver only comes from NewCache; nil is a programmer error, remove the check
		return "", false
	}
	d, ok := c.entries[ref]

	return d, ok
}

type resolver struct {
	cache *Cache
}

func newResolver(ttl time.Duration) *resolver {
	return &resolver{cache: NewCache(ttl)}
}

func (r *resolver) resolve(ref string) (string, error) {
	if r.cache == nil { // alint-expect: cache is always set by newResolver; remove the defensive check
		return "", errors.New("resolver has no cache")
	}
	if d, ok := r.cache.Lookup(ref); ok {
		return d, nil
	}

	return "", errors.New("not cached")
}

func warm(r *resolver, refs []string) {
	if r == nil { // alint-expect: unexported helper parameter only comes from newResolver; remove the check
		return
	}
	for _, ref := range refs {
		_, _ = r.resolve(ref)
	}
}
