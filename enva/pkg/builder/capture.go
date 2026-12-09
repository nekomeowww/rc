package builder

import (
	"errors"
	"fmt"
	"os"

	"github.com/nekomeowww/rc/enva/pkg/fslayer"
)

// captureLayer snapshots opts.Root again and writes what changed since
// before as the layer file name in outputDir. It creates the file through
// os.Root, so a symlink a step planted in outputDir cannot redirect it.
func captureLayer(opts fslayer.Options, before *fslayer.Snapshot, outputDir, name string) (fslayer.Stats, error) {
	after, err := fslayer.Take(opts)
	if err != nil {
		return fslayer.Stats{}, err
	}

	root, err := os.OpenRoot(outputDir)
	if err != nil {
		return fslayer.Stats{}, fmt.Errorf("open output dir: %w", err)
	}

	defer func() {
		_ = root.Close()
	}()

	f, err := root.Create(name)
	if err != nil {
		return fslayer.Stats{}, fmt.Errorf("create layer file: %w", err)
	}

	stats, err := fslayer.WriteLayer(f, after, fslayer.Diff(before, after))

	return stats, errors.Join(err, f.Close())
}
