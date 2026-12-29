package fixtures

import "slices"

type GoodLimit struct {
	Max int
}

func (l *GoodLimit) DeepCopy() *GoodLimit {
	if l == nil {
		return nil
	}

	cp := *l

	return &cp
}

type GoodLayerInput struct {
	PrimaryLimit   *GoodLimit
	SecondaryLimit *GoodLimit
	ExtraArgs      []string
}

type GoodRuntimeConfig struct {
	PrimaryLimit   *GoodLimit
	SecondaryLimit *GoodLimit
	ExtraArgs      []string
}

// Deep-copies every mutable pointer and slice field consistently.
func (c GoodRuntimeConfig) WithLayer(in GoodLayerInput) GoodRuntimeConfig {
	out := GoodRuntimeConfig{
		PrimaryLimit:   in.PrimaryLimit.DeepCopy(),
		SecondaryLimit: in.SecondaryLimit.DeepCopy(),
	}
	if len(in.ExtraArgs) > 0 {
		out.ExtraArgs = slices.Clone(in.ExtraArgs)
	}

	return out
}

type GoodContainerSpec struct {
	Name    string
	Command []string
}

type GoodJobBuilder struct {
	RestartPolicy string
	Containers    []GoodContainerSpec
}

func newGoodJobBuilder(restartPolicy string) *GoodJobBuilder {
	return &GoodJobBuilder{
		RestartPolicy: restartPolicy,
	}
}

func (b *GoodJobBuilder) AddContainer(c GoodContainerSpec) {
	b.Containers = append(b.Containers, c)
}

// Passes varying policy directly and adds the final container without mutating or renaming a base placeholder.
func BuildGoodRestoreJobSpec(args []string) *GoodJobBuilder {
	job := newGoodJobBuilder("Never")
	job.AddContainer(GoodContainerSpec{
		Name:    "restore-worker",
		Command: slices.Clone(args),
	})

	return job
}
