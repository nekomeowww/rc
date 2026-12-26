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

// Package archiveartifacts provides stateless Kubernetes CRUD, ownership
// checks, UID-guarded deletion, and Job Pod inspection for Workspace S3
// storage-archive Pods, Jobs, and credential Secrets.
package archiveartifacts

import (
	"context"
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// CheckOwner verifies that obj is controlled by ws. Archive names can be reused
// across Workspace incarnations; a successful push only authorizes removing
// Home when the Job belongs to this Workspace incarnation.
func CheckOwner(ws *workspacesv1alpha1.Workspace, obj client.Object) error {
	if !metav1.IsControlledBy(obj, ws) {
		return fmt.Errorf("archive object %s is not controlled by Workspace %s", obj.GetName(), ws.Name)
	}

	return nil
}

// FindOneLive reads dst directly from the live APIReader. It returns (false,
// nil) when the object does not exist.
func FindOneLive(ctx context.Context, live client.Reader, key client.ObjectKey, dst client.Object) (bool, error) {
	err := live.Get(ctx, key, dst)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("get archive object %s: %w", key.Name, err)
	}

	return true, nil
}

// CreateOwned sets ws as the controller owner of obj and creates it, ignoring
// AlreadyExists so concurrent passes converge idempotently.
func CreateOwned(ctx context.Context, kube client.Client, ws *workspacesv1alpha1.Workspace, obj client.Object, kind string) error {
	err := controllerutil.SetControllerReference(ws, obj, kube.Scheme())
	if err != nil {
		return fmt.Errorf("set Workspace owner on %s: %w", kind, err)
	}

	err = kube.Create(ctx, obj)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create %s: %w", kind, err)
	}

	return nil
}

// DeleteObservedOwned deletes an already-observed archive object using its UID
// precondition (and Background propagation for Jobs). It returns (true, nil)
// only when the object is foreign-owned during Workspace deletion (so an
// unrelated object never blocks finalizer removal), and (false, nil) while
// deletion is in flight.
func DeleteObservedOwned(
	ctx context.Context, kube client.Client,
	ws *workspacesv1alpha1.Workspace,
	obj client.Object,
	kind string,
) (bool, error) {
	err := CheckOwner(ws, obj)
	if err != nil {
		if !ws.DeletionTimestamp.IsZero() {
			// An unrelated object must not block removal of the Workspace finalizer.
			return true, nil
		}

		return false, err
	}

	if !obj.GetDeletionTimestamp().IsZero() {
		return false, nil
	}

	uid := obj.GetUID()
	opts := []client.DeleteOption{client.Preconditions{UID: &uid}}

	if _, isJob := obj.(*batchv1.Job); isJob {
		opts = append(opts, client.PropagationPolicy(metav1.DeletePropagationBackground))
	}

	err = kube.Delete(ctx, obj, opts...)
	if err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("delete %s: %w", kind, err)
	}

	return false, nil
}

// DeleteOwnedLive looks up key directly from the live APIReader and deletes it
// via DeleteObservedOwned. It returns (true, nil) once the object is absent.
func DeleteOwnedLive[T any, P interface {
	*T
	client.Object
}](
	ctx context.Context, kube client.Client, live client.Reader,
	owner *workspacesv1alpha1.Workspace,
	key client.ObjectKey,
	description string,
) (bool, error) {
	obj := P(new(T))

	err := live.Get(ctx, key, obj)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return true, nil
		}

		return false, fmt.Errorf("get %s: %w", description, err)
	}

	return DeleteObservedOwned(ctx, kube, owner, obj, description)
}

// DeleteOwnedSecretLive reads the archive credentials Secret name in the
// namespace of ws from the live APIReader and deletes it with its UID as a precondition when ws
// controls it. A missing Secret and a Secret that ws does not control are left
// alone: the name is deterministic, so a Secret of that name may belong to
// another controller.
func DeleteOwnedSecretLive(
	ctx context.Context, kube client.Client, live client.Reader,
	ws *workspacesv1alpha1.Workspace,
	name string,
) error {
	secret := new(corev1.Secret)

	found, err := FindOneLive(ctx, live, client.ObjectKey{Namespace: ws.Namespace, Name: name}, secret)
	if err != nil || !found {
		return err
	}

	if !metav1.IsControlledBy(secret, ws) {
		return nil
	}

	_, err = DeleteObservedOwned(ctx, kube, ws, secret, "archive creds Secret")

	return err
}

// FindJobTerminatedStatusLive lists Pods belonging to job via the live
// APIReader and returns the first terminated container state matching match,
// or nil when none matches. A List error is returned, so a caller never
// mistakes an unreadable Job for one without a matching termination.
func FindJobTerminatedStatusLive(
	ctx context.Context, live client.Reader,
	job *batchv1.Job,
	match func(*corev1.ContainerStateTerminated) bool,
) (*corev1.ContainerStateTerminated, error) {
	pods := new(corev1.PodList)

	err := live.List(
		ctx,
		pods,
		client.InNamespace(job.Namespace),
		client.MatchingLabels{"job-name": job.Name},
	)
	if err != nil {
		return nil, fmt.Errorf("list Pods of Job %s: %w", job.Name, err)
	}

	for i := range pods.Items {
		pod := &pods.Items[i]
		for _, cs := range pod.Status.ContainerStatuses {
			if cs.State.Terminated != nil && match(cs.State.Terminated) {
				return cs.State.Terminated, nil
			}
		}
	}

	return nil, nil
}
