package envspec

import (
	"strconv"
)

// fieldPath is the JSON path of a field inside an EnvSpec, such as
// system.layers[0].env["FOO"].
type fieldPath string

// Field returns the path of the named child field.
func (p fieldPath) Field(name string) fieldPath {
	if p == "" {
		return fieldPath(name)
	}

	return p + "." + fieldPath(name)
}

// Index returns the path of the i-th list item.
func (p fieldPath) Index(i int) fieldPath {
	return p + "[" + fieldPath(strconv.Itoa(i)) + "]"
}

// Key returns the path of the map entry under key.
func (p fieldPath) Key(key string) fieldPath {
	return p + "[" + fieldPath(strconv.Quote(key)) + "]"
}

// String returns the path as text.
func (p fieldPath) String() string {
	return string(p)
}
