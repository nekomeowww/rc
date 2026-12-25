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

package configs

import (
	"context"
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
)

// Values of metadata.LabelSecretConsumer that name the domain that labeled a
// Secret.
const (
	// SecretConsumerDevices marks the token and Workspace devices Secrets
	// that the Device controller creates.
	SecretConsumerDevices = "devices"
	// SecretConsumerWorkspaces marks the Secrets a Workspace references and
	// the Data Plane token Secret the Workspace controller creates.
	SecretConsumerWorkspaces = "workspaces"
)

// SecretCacheSelector selects the Secrets the manager caches: those that
// carry metadata.LabelSecretConsumer, with any value. A label selector cannot
// OR across keys, so every consumer shares this one key, and a Secret without
// it never enters the manager's memory.
func SecretCacheSelector() labels.Selector {
	consumer, err := labels.NewRequirement(metadata.LabelSecretConsumer, selection.Exists, nil)
	if err != nil {
		// NOTICE: NewRequirement fails only for an invalid key or for values
		// passed with Exists; metadata.LabelSecretConsumer is a valid
		// constant key and no values are passed.
		panic(fmt.Sprintf("build Secret cache selector: %v", err))
	}

	return labels.NewSelector().Add(*consumer)
}

// WithCacheLabel returns a copy of objectLabels with
// metadata.LabelSecretConsumer set to consumer when the key is absent. It
// never changes a value another consumer set.
func WithCacheLabel(objectLabels map[string]string, consumer string) map[string]string {
	next := maps.Clone(objectLabels)
	if next == nil {
		next = make(map[string]string)
	}

	if _, ok := next[metadata.LabelSecretConsumer]; !ok {
		next[metadata.LabelSecretConsumer] = consumer
	}

	return next
}

// LabelSecretForCache patches metadata.LabelSecretConsumer=consumer onto
// secret, a Secret rc does not own, as read from the API server. The patch
// changes only the label and carries an optimistic lock, so a concurrent
// change to the Secret makes it fail instead of being overwritten. A Secret
// that already carries the key is not patched.
func LabelSecretForCache(ctx context.Context, c client.Client, secret *corev1.Secret, consumer string) error {
	if HasCacheLabel(secret) {
		return nil
	}

	labeled := secret.DeepCopy()
	labeled.Labels = WithCacheLabel(labeled.Labels, consumer)

	err := c.Patch(ctx, labeled, client.MergeFromWithOptions(secret, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return fmt.Errorf("label Secret %s for the rc cache: %w", secret.Name, err)
	}

	return nil
}
