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
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// RuntimePodKeyOf returns the NamespacedName of workspace's active runtime Pod,
// preferring Status.RuntimePodName (for adopted WarmPool Pods) and falling back
// to workspace.Name.
func RuntimePodKeyOf(ws *workspacesv1alpha1.Workspace) types.NamespacedName {
	name := ws.Status.RuntimePodName
	if name == "" {
		name = ws.Name
	}

	return types.NamespacedName{
		Namespace: ws.Namespace,
		Name:      name,
	}
}

// RuntimePodStore provides typed live and cached reads plus UID-guarded
// deletion for Workspace runtime Pods.
type RuntimePodStore struct {
	kube *reconcilex.Kube
}

// NewRuntimePodStore constructs a RuntimePodStore backed by kube.
func NewRuntimePodStore(kube *reconcilex.Kube) *RuntimePodStore {
	return &RuntimePodStore{kube: kube}
}

// GetOneOf reads workspace's runtime Pod directly from the live APIReader.
func (s *RuntimePodStore) GetOneOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error) {
	return s.kube.GetOne[*corev1.Pod](ctx, RuntimePodKeyOf(ws))
}

// GetCachedOneOf reads workspace's runtime Pod from the informer cache.
func (s *RuntimePodStore) GetCachedOneOf(ctx context.Context, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error) {
	return s.kube.GetCachedOne[*corev1.Pod](ctx, RuntimePodKeyOf(ws))
}

// DeleteOneWithUID deletes pod using a UID precondition so a recreated Pod with
// the same name is never deleted by mistake. NotFound errors are ignored.
func (s *RuntimePodStore) DeleteOneWithUID(ctx context.Context, pod *corev1.Pod) error {
	if pod == nil {
		return nil
	}

	_, err := s.kube.DeleteOne(ctx, pod, client.Preconditions{UID: &pod.UID})
	if err != nil {
		return fmt.Errorf("delete Workspace runtime Pod %s: %w", pod.Name, err)
	}

	return nil
}
