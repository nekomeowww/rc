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

package devices

import (
	"context"
	"fmt"
	"time"

	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// suspendAwaitPoll is how often the warm pool controller polls a terminating
// ResourceClaimTemplate.
//
// TODO: the DeviceWarmPool controller moves to watches in a later change.
const suspendAwaitPoll = 2 * time.Second

func ensureGPUTemplate(
	ctx context.Context,
	kube *reconcilex.Kube,
	owner metav1.Object,
	desired *resourcev1.ResourceClaimTemplate,
) error {
	key := types.NamespacedName{
		Namespace: desired.Namespace,
		Name:      desired.Name,
	}

	existing, err := kube.GetOne[*resourcev1.ResourceClaimTemplate](ctx, key)
	if err == nil {
		if !existing.DeletionTimestamp.IsZero() {
			return reconcilex.RequeueAfter(suspendAwaitPoll)
		}

		if !metav1.IsControlledBy(existing, owner) {
			return fmt.Errorf("ResourceClaimTemplate %s is not controlled by %s", desired.Name, owner.GetName())
		}

		return nil
	}

	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	err = kube.Client().Create(ctx, desired.DeepCopy())
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	return nil
}
