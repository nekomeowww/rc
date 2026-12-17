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
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/needypod"
)

// Config is the manager's needy configuration.
type Config = needypod.Config

func setActorReady(actor *workspacesv1alpha1.Actor, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&actor.Status.Conditions, metav1.Condition{
		Type:               workspacesv1alpha1.ActorConditionReady,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: actor.Generation,
	})
}
