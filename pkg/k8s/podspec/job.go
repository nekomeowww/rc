/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package podspec

import (
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Job is an immutable-by-derivation batchv1.Job template. Derive specialized
// Jobs with Extend without mutating the base template, then compile with Build.
type Job struct {
	meta    metav1.ObjectMeta
	spec    batchv1.JobSpec
	podMeta metav1.ObjectMeta
	pod     *Pod
}

// NewJob creates a new Job template with meta and applies fn to configure it.
func NewJob(meta metav1.ObjectMeta, fn func(*Job)) *Job {
	job := &Job{
		meta: *meta.DeepCopy(),
	}
	if fn != nil {
		fn(job)
	}

	return job
}

// Extend deep-clones j, applies fn to the clone, and returns the derived Job
// template without mutating j.
func (j *Job) Extend(fn func(*Job)) *Job {
	var clone *Job
	if j == nil {
		clone = &Job{}
	} else {
		clone = j.clone()
	}

	if fn != nil {
		fn(clone)
	}

	return clone
}

// Meta replaces ObjectMeta on the Job.
func (j *Job) Meta(meta metav1.ObjectMeta) {
	j.meta = *meta.DeepCopy()
}

// BackoffLimit sets Spec.BackoffLimit on the Job.
func (j *Job) BackoffLimit(limit int32) {
	l := limit
	j.spec.BackoffLimit = &l
}

// ActiveDeadlineSeconds sets Spec.ActiveDeadlineSeconds on the Job.
func (j *Job) ActiveDeadlineSeconds(seconds int64) {
	s := seconds
	j.spec.ActiveDeadlineSeconds = &s
}

// TTLSecondsAfterFinished sets Spec.TTLSecondsAfterFinished on the Job.
func (j *Job) TTLSecondsAfterFinished(seconds int32) {
	s := seconds
	j.spec.TTLSecondsAfterFinished = &s
}

// Parallelism sets Spec.Parallelism on the Job.
func (j *Job) Parallelism(parallelism int32) {
	p := parallelism
	j.spec.Parallelism = &p
}

// Completions sets Spec.Completions on the Job.
func (j *Job) Completions(completions int32) {
	c := completions
	j.spec.Completions = &c
}

// Pod defines (or extends, when the Job already has a Pod template) the Job's
// Pod template with podMeta and fn.
func (j *Job) Pod(meta metav1.ObjectMeta, fn func(*Pod)) {
	j.podMeta = *meta.DeepCopy()
	if j.pod == nil {
		j.pod = NewPod(fn)
		return
	}

	j.pod = j.pod.Extend(fn)
}

// ExtendPod derives the Job's existing Pod template without changing its
// PodTemplate ObjectMeta.
func (j *Job) ExtendPod(fn func(*Pod)) {
	if j.pod == nil {
		j.pod = NewPod(fn)
		return
	}

	j.pod = j.pod.Extend(fn)
}

// PodFrom clones base, applies fn to the clone, and attaches it as the Job's
// Pod template with meta.
func (j *Job) PodFrom(base *Pod, meta metav1.ObjectMeta, fn func(*Pod)) {
	j.podMeta = *meta.DeepCopy()
	j.pod = base.Extend(fn)
}

// Build compiles j into a validated *batchv1.Job.
func (j *Job) Build() (*batchv1.Job, error) {
	if j == nil {
		return &batchv1.Job{}, nil
	}

	podSpec, err := j.pod.BuildSpec()
	if err != nil {
		return nil, err
	}

	spec := *j.spec.DeepCopy()
	spec.Template = corev1.PodTemplateSpec{
		ObjectMeta: *j.podMeta.DeepCopy(),
		Spec:       podSpec,
	}

	return &batchv1.Job{
		ObjectMeta: *j.meta.DeepCopy(),
		Spec:       spec,
	}, nil
}

// MustBuild compiles j into a *batchv1.Job, panicking if validation fails.
func (j *Job) MustBuild() *batchv1.Job {
	job, err := j.Build()
	if err != nil {
		panic(fmt.Sprintf("podspec: invalid job: %v", err))
	}

	return job
}

func (j *Job) clone() *Job {
	var podClone *Pod
	if j.pod != nil {
		podClone = j.pod.clone()
	}

	return &Job{
		meta:    *j.meta.DeepCopy(),
		spec:    *j.spec.DeepCopy(),
		podMeta: *j.podMeta.DeepCopy(),
		pod:     podClone,
	}
}
