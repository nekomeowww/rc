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

package needy

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/needypod"
)

const (
	// actorCredentialRevokedAnnotation records that the actor runner's
	// credential was revoked after its Pod ended.
	actorCredentialRevokedAnnotation = metadata.AnnotationNeedyCredentialRevoked
	annotationTrue                   = "true"
)

func setActorReady(actor *workspacesv1alpha1.Actor, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&actor.Status.Conditions, metav1.Condition{
		Type:               workspacesv1alpha1.ActorConditionReady,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: actor.Generation,
	})
}

func isBridgePodRunning(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning || pod.Status.PodIP == "" {
		return false
	}

	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == needypod.ActorBridgeContainer && status.State.Running != nil {
			return true
		}
	}

	return false
}

func needsCredentialRevocation(actor *workspacesv1alpha1.Actor) bool {
	return actor.Status.RunnerName != "" && actor.Annotations[actorCredentialRevokedAnnotation] == ""
}

func markCredentialRevoked(actor *workspacesv1alpha1.Actor) {
	if actor.Annotations == nil {
		actor.Annotations = make(map[string]string)
	}

	actor.Annotations[actorCredentialRevokedAnnotation] = annotationTrue
}
