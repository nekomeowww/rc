// Package jcs serializes JSON in the canonical form of RFC 8785, the JSON
// Canonicalization Scheme (JCS), so equal values always hash to the same
// bytes.
//
// Reference: https://datatracker.ietf.org/doc/html/rfc8785
package jcs

import (
	"bytes"
	"encoding/json"
	"fmt"

	gowebpkijcs "github.com/gowebpki/jcs"
)

// Canonicalize serializes any JSON-encodable Go value according to RFC 8785.
func Canonicalize(v any) ([]byte, error) {
	var buf bytes.Buffer

	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)

	err := enc.Encode(v)
	if err != nil {
		return nil, fmt.Errorf("encode: %w", err)
	}

	out, err := gowebpkijcs.Transform(bytes.TrimSpace(buf.Bytes()))
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	return out, nil
}

// CanonicalizeBytes parses raw JSON bytes and re-emits them in RFC 8785 canonical form.
func CanonicalizeBytes(raw []byte) ([]byte, error) {
	out, err := gowebpkijcs.Transform(raw)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	return out, nil
}
