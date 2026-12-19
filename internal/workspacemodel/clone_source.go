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

package workspacemodel

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// GetCloneSource reads the revision PVC from the live reader and checks its
// ownership, availability and compatibility with the Environment's storage.
// A named source that has not appeared yet yields a retryable plan rejection.
func GetCloneSource(ctx context.Context, reader client.Reader, env *workspacesv1alpha1.WorkspaceEnvironment, name string) (*corev1.PersistentVolumeClaim, error) {
	if name == "" {
		return nil, workspaceobj.PermanentRejection(workspacesv1alpha1.ReasonVolumeClaimLost, "Environment revision has no source PVC")
	}

	claim := new(corev1.PersistentVolumeClaim)
	err := reader.Get(ctx, client.ObjectKey{Namespace: env.Namespace, Name: name}, claim)
	if errors.IsNotFound(err) {
		return nil, workspaceobj.RetryableRejection(workspaceobj.ReasonEnvironmentNotReady, fmt.Sprintf("Waiting for source PVC %s of WorkspaceEnvironment %s", name, env.Name))
	}
	if err != nil {
		return nil, fmt.Errorf("get source PVC %s: %w", name, err)
	}

	err = volumeclaim.CheckOwner(claim, env)
	if err != nil {
		return nil, workspaceobj.PermanentRejection(workspacesv1alpha1.ReasonVolumeClaimConflict, err.Error())
	}

	if claim.Status.Phase == corev1.ClaimLost || !claim.DeletionTimestamp.IsZero() {
		return nil, workspaceobj.PermanentRejection(workspacesv1alpha1.ReasonVolumeClaimLost, fmt.Sprintf("Source PVC %s is lost or terminating", name))
	}

	mode := ptr.Deref(claim.Spec.VolumeMode, corev1.PersistentVolumeFilesystem)
	if expected := env.Spec.Storage.VolumeMode; expected != nil && *expected != mode {
		return nil, workspaceobj.PermanentRejection(workspacesv1alpha1.ReasonVolumeClaimConflict, fmt.Sprintf("Source PVC %s volumeMode=%s conflicts with requested volumeMode=%s", name, mode, *expected))
	}

	return claim, nil
}
