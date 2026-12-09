// Package jcs serializes JSON in the canonical form of RFC 8785, the JSON
// Canonicalization Scheme (JCS), so equal values always hash to the same
// bytes.
//
// Reference: https://datatracker.ietf.org/doc/html/rfc8785
package jcs

import (
	"bytes"
	"encoding/json"

	gowebpkijcs "github.com/gowebpki/jcs"
)

// Canonicalize serializes any JSON-encodable Go value according to RFC 8785.
func Canonicalize(v any) ([]byte, error) {
	var buf bytes.Buffer

	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)

	if err := enc.Encode(v); err != nil {
		return nil, err
	}

	return gowebpkijcs.Transform(bytes.TrimSpace(buf.Bytes()))
}

// CanonicalizeBytes parses raw JSON bytes and re-emits them in RFC 8785 canonical form.
func CanonicalizeBytes(raw []byte) ([]byte, error) {
	return gowebpkijcs.Transform(raw)
}
