package fixtures

import "slices"

type Limit struct {
	Max int
}

func (l *Limit) DeepCopy() *Limit {
	if l == nil {
		return nil
	}

	cp := *l

	return &cp
}

type LayerInput struct {
	PrimaryLimit   *Limit
	SecondaryLimit *Limit
	ExtraArgs      []string
}

type RuntimeConfig struct {
	PrimaryLimit   *Limit
	SecondaryLimit *Limit
	ExtraArgs      []string
}

// alint-expect: partial shallow-copy in config-merge method (deep-copies PrimaryLimit while aliasing SecondaryLimit and ExtraArgs)
func (c RuntimeConfig) WithLayer(in LayerInput) RuntimeConfig {
	out := RuntimeConfig{
		PrimaryLimit:   in.PrimaryLimit.DeepCopy(),
		SecondaryLimit: in.SecondaryLimit,
	}
	if len(in.ExtraArgs) > 0 {
		out.ExtraArgs = in.ExtraArgs
	}

	return out
}

type ContainerSpec struct {
	Name    string
	Command []string
}

type JobBuilder struct {
	RestartPolicy string
	Containers    []ContainerSpec
}

func baseJobBuilder() *JobBuilder {
	return &JobBuilder{
		RestartPolicy: "OnFailure",
		Containers: []ContainerSpec{
			{Name: "push-worker"},
		},
	}
}

func (b *JobBuilder) SetRestartPolicy(policy string) {
	b.RestartPolicy = policy
}

func (b *JobBuilder) OverrideContainer(name string, fn func(*ContainerSpec)) {
	for i := range b.Containers {
		if b.Containers[i].Name == name {
			fn(&b.Containers[i])
		}
	}
}

// alint-expect: construct-then-override builder hardcodes restart policy and container name then immediately overwrites and renames them
func BuildRestoreJobSpec(args []string) *JobBuilder {
	job := baseJobBuilder()
	job.SetRestartPolicy("Never")
	job.OverrideContainer("push-worker", func(c *ContainerSpec) {
		c.Name = "restore-worker"
		c.Command = slices.Clone(args)
	})

	return job
}
