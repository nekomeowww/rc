package detect

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/samber/lo"
	"golang.org/x/exp/collection/set"
)

// Registry holds Detectors and runs them together.
type Registry struct {
	detectors []Detector
}

// NewRegistry returns a Registry with detectors registered in order.
func NewRegistry(detectors ...Detector) (*Registry, error) {
	r := &Registry{}
	for _, d := range detectors {
		err := r.Register(d)
		if err != nil {
			return nil, err
		}
	}

	return r, nil
}

// Register adds d after the detectors already registered. Registration order
// is the order of results within a group, so an earlier detector wins when
// two report the same tool.
func (r *Registry) Register(d Detector) error {
	if d == nil {
		return errors.New("detector is nil")
	}

	if d.Name() == "" {
		return errors.New("detector has an empty name")
	}

	if slices.ContainsFunc(r.detectors, func(existing Detector) bool {
		return existing.Name() == d.Name()
	}) {
		return fmt.Errorf("detector %q is already registered", d.Name())
	}

	r.detectors = append(r.detectors, d)

	return nil
}

// Detectors returns the registered detectors in registration order.
func (r *Registry) Detectors() []Detector {
	return slices.Clone(r.detectors)
}

// Run runs every registered detector over fsys. A failing detector does not
// stop the others: Run returns the results of the detectors that succeeded
// together with the errors of those that failed, joined. A result that fails
// validation is dropped and reported as an error of its detector.
//
// Results are ordered by Group (see Groups), then by detector registration
// order, then in the order each detector returned them.
//
// A tool that the default environment of an overlay provides is reported
// with Ignored set, unless the detector that found it also reported a tool
// manager: a version a tool manager configuration pins is the repository's
// explicit choice, while a language detector only infers the tool from the
// files it saw.
func (r *Registry) Run(ctx context.Context, fsys fs.FS) (Results, error) {
	type ranked struct {
		Result

		detector int
		index    int
	}

	var (
		found []ranked
		errs  []error
	)

	for i, d := range r.detectors {
		err := ctx.Err()
		if err != nil {
			errs = append(errs, fmt.Errorf("detector %q: %w", d.Name(), err))
			continue
		}

		results, err := d.Detect(ctx, fsys)
		if err != nil {
			errs = append(errs, fmt.Errorf("detector %q: %w", d.Name(), err))
			continue
		}

		for j, res := range results {
			err := res.validate()
			if err != nil {
				errs = append(errs, fmt.Errorf("detector %q: %w", d.Name(), err))
				continue
			}

			res.Detector = d.Name()
			found = append(found, ranked{
				Result:   res,
				detector: i,
				index:    j,
			})
		}
	}

	slices.SortFunc(found, func(a, b ranked) int {
		return cmp.Or(
			cmp.Compare(a.Group.order(), b.Group.order()),
			cmp.Compare(a.detector, b.detector),
			cmp.Compare(a.index, b.index),
		)
	})

	out := Results(lo.Map(found, func(f ranked, _ int) Result { return f.Result }))

	out.ignoreProvidedTools()

	return out, errors.Join(errs...)
}

// ignoreProvidedTools sets Ignored on the tools language detectors report
// that the default environment of an overlay provides. See Run.
func (rs Results) ignoreProvidedTools() {
	providedBy := make(map[string]string)
	managers := make(set.Set[string])

	for _, r := range rs {
		switch r.Group {
		case GroupOverlay:
			if r.EnvName != "" {
				continue
			}

			for _, tool := range r.Provides {
				if _, ok := providedBy[tool]; !ok {
					providedBy[tool] = r.Name
				}
			}
		case GroupToolManager:
			managers.Insert(r.Detector)
		case GroupTool:
		}
	}

	for i, r := range rs {
		overlay, ok := providedBy[r.Name]
		if r.Group != GroupTool || !ok || managers.Contains(r.Detector) {
			continue
		}

		rs[i].Ignored = "provided by overlay " + overlay
	}
}
