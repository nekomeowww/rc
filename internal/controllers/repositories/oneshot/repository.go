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

package oneshot

import (
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// Gate returns the Repository access gate of a pass. Its reads bypass the
// cache: the gate is a compare-and-swap that runs only before a consumer is
// created or after it stopped.
func Gate[T client.Object](pass *reconcilex.Pass[T]) volumeaccess.Gate {
	return volumeaccess.Gate{Client: pass.Kube().Client(), Reader: pass.Kube().LiveReader()}
}

// StopJob deletes the request's Job with foreground propagation, so its Pods
// stop before the Job disappears. It does nothing for a Job that is already
// terminating.
func StopJob[T client.Object](pass *reconcilex.Pass[T], job *batchv1.Job) error {
	if !job.DeletionTimestamp.IsZero() {
		return nil
	}

	uid := job.UID
	policy := metav1.DeletePropagationForeground

	err := pass.Kube().Client().Delete(pass, job, &client.DeleteOptions{PropagationPolicy: &policy, Preconditions: &metav1.Preconditions{UID: &uid}})
	if client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("stop Job %s: %w", job.Name, err)
	}

	return nil
}

// JobPodsStopped reports whether every Pod of jobName has terminated. Pods
// that use a volume keep its reservation until they stop: a lost or finished
// Job alone is no proof of that.
func JobPodsStopped[T client.Object](pass *reconcilex.Pass[T], jobName string) (bool, error) {
	pods, err := pass.List[corev1.PodList](client.InNamespace(pass.Object().GetNamespace()), client.MatchingLabels{batchv1.JobNameLabel: jobName})
	if err != nil {
		return false, err
	}

	for index := range pods.Items {
		if !conditions.IsPodTerminal(&pods.Items[index]) {
			return false, nil
		}
	}

	return true, nil
}

// RetainJob sets a finished Job's TTL so Kubernetes removes it after the
// request no longer needs it.
func RetainJob[T client.Object](pass *reconcilex.Pass[T], job *batchv1.Job, seconds int32) error {
	if job.Spec.TTLSecondsAfterFinished != nil || !job.DeletionTimestamp.IsZero() {
		return nil
	}

	next := job.DeepCopy()
	next.Spec.TTLSecondsAfterFinished = new(seconds)

	err := pass.Kube().Client().Patch(pass, next, client.MergeFromWithOptions(job, client.MergeFromWithOptimisticLock{}))
	if client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("set TTL on Job %s: %w", job.Name, err)
	}

	return nil
}

// ReleaseRepository waits for the request's Job and its Pods to stop, then
// drops holderKey from the Repository named repositoryName. While the request
// is being deleted it stops the Job first. It reports done once nothing of
// the request uses the parent volume any more. A holder the cached Lease
// does not show costs no API call.
func ReleaseRepository[T client.Object](pass *reconcilex.Pass[T], repositoryName, holderKey, jobName string) (bool, error) {
	held, err := CheckHeld(pass, repositoryName, holderKey)
	if err != nil {
		return false, err
	}

	if jobName != "" {
		stopped, err := SettleJob(pass, jobName, held)
		if err != nil || !stopped {
			return false, err
		}
	}

	if !held {
		return true, nil
	}

	// NOTICE: releasing a Repository Write holder lets waiting clones snapshot
	// the parent volume immediately. Confirm outside the cache that no
	// VolumeAttachment remains on the parent PV after the Job Pod exits.
	repository, err := pass.Get[repositoriesv1alpha1.Repository](client.ObjectKey{
		Namespace: pass.Object().GetNamespace(),
		Name:      repositoryName,
	})
	if err != nil {
		return false, err
	}

	if repository != nil && repository.Status.VolumeClaimName != "" {
		attached, err := volumeclaim.ClaimNameHasVolumeAttachment(pass, pass.Kube().LiveReader(), repository.Namespace, repository.Status.VolumeClaimName)
		if err != nil {
			return false, err
		}

		if attached {
			return false, nil
		}
	}

	return true, ReleaseHolder(pass, repositoryName, holderKey)
}

// SettleJob stops the request's Job while the request is being deleted, and
// otherwise hands a finished Job to Kubernetes retention. It reports whether
// every Pod of the Job has stopped. With confirm, a Job or Pod that the cache
// does not show is looked up outside the cache before the Job counts as
// stopped.
func SettleJob[T client.Object](pass *reconcilex.Pass[T], jobName string, confirm bool) (bool, error) {
	key := client.ObjectKey{Namespace: pass.Object().GetNamespace(), Name: jobName}

	job, err := pass.Get[batchv1.Job](key)
	if err != nil {
		return false, err
	}

	if job == nil && confirm {
		// NOTICE: the caller releases the parent volume next, and a Job the
		// cache has not delivered yet can still start a Pod beside the next
		// writer, so its absence is confirmed outside the cache.
		job, err = pass.GetLive[batchv1.Job](key)
		if err != nil {
			return false, err
		}
	}

	if job != nil && metav1.IsControlledBy(job, pass.Object()) {
		if !pass.Object().GetDeletionTimestamp().IsZero() {
			return false, StopJob(pass, job)
		}

		if !repoobj.JobFinished(job) {
			return false, nil
		}

		err := RetainJob(pass, job, repoobj.ExecJobTTLSeconds)
		if err != nil {
			return false, err
		}

		// A finished Job starts no Pod, and its Pods have terminated.
		return JobPodsStopped(pass, jobName)
	}

	stopped, err := JobPodsStopped(pass, jobName)
	if err != nil || !stopped || !confirm {
		return stopped, err
	}

	// NOTICE: Pods outlive a Job deleted in the background, so with the Job
	// gone they are confirmed outside the cache.
	return jobPodsStoppedLive(pass, jobName)
}

func jobPodsStoppedLive[T client.Object](pass *reconcilex.Pass[T], jobName string) (bool, error) {
	pods, err := pass.ListLive[corev1.PodList](client.InNamespace(pass.Object().GetNamespace()), client.MatchingLabels{batchv1.JobNameLabel: jobName})
	if err != nil {
		return false, err
	}

	for index := range pods.Items {
		if !conditions.IsPodTerminal(&pods.Items[index]) {
			return false, nil
		}
	}

	return true, nil
}

// CheckHeld reports whether the cached access Lease of the current Repository
// named repositoryName holds holderKey. A missing Repository holds nothing.
func CheckHeld[T client.Object](pass *reconcilex.Pass[T], repositoryName, holderKey string) (bool, error) {
	repository, err := pass.Get[repositoriesv1alpha1.Repository](client.ObjectKey{Namespace: pass.Object().GetNamespace(), Name: repositoryName})
	if err != nil || repository == nil {
		return false, err
	}

	lease, err := pass.Get[coordinationv1.Lease](volumeaccess.LeaseKey(repository))
	if err != nil {
		return false, err
	}

	return volumeaccess.Holds(lease, holderKey), nil
}

// ReleaseHolder drops holderKey from the current Repository named
// repositoryName. It reads the access Lease from the cache first, so a holder
// that is already gone costs no API call.
func ReleaseHolder[T client.Object](pass *reconcilex.Pass[T], repositoryName, holderKey string) error {
	repository, err := pass.Get[repositoriesv1alpha1.Repository](client.ObjectKey{Namespace: pass.Object().GetNamespace(), Name: repositoryName})
	if err != nil || repository == nil {
		return err
	}

	lease, err := pass.Get[coordinationv1.Lease](volumeaccess.LeaseKey(repository))
	if err != nil {
		return err
	}

	if !volumeaccess.Holds(lease, holderKey) {
		return nil
	}

	err = Gate(pass).Release(pass, repository, holderKey)
	if err != nil {
		return fmt.Errorf("release Repository %s: %w", repositoryName, err)
	}

	return nil
}
