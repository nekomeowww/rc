//go:build !linux

package fslayer

// readXattrs keeps no extended attributes outside Linux.
func readXattrs(string) (map[string]string, error) {
	return nil, nil
}
