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

package needypod

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestShortUIDNames(t *testing.T) {
	t.Parallel()

	t.Run("ActorRunnerName does not panic on short or empty UID", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "actor-", ActorRunnerName(""))
		assert.Equal(t, "actor-abc", ActorRunnerName("a-b-c"))
		assert.Equal(t, "actor-123456789012", ActorRunnerName("1234-5678-9012-3456"))
	})

	t.Run("ActorRunName does not panic on short or empty UID", func(t *testing.T) {
		t.Parallel()

		const actorName = "run"

		assert.Equal(t, "run-", ActorRunName(&workspacesv1alpha1.Actor{
			Name: actorName,
		}))
		assert.Equal(t, "run-abc", ActorRunName(&workspacesv1alpha1.Actor{
			Name: actorName,
			UID:  types.UID("a-b-c"),
		}))
		assert.Equal(t, "run-12345678", ActorRunName(&workspacesv1alpha1.Actor{
			Name: actorName,
			UID:  types.UID("1234-5678-9012"),
		}))
	})
}

func TestDNSLabelNames(t *testing.T) {
	t.Parallel()

	t.Run("WorkspaceRunnerName stays within DNS-1123 label limit", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "ws-dev", WorkspaceRunnerName("dev"))

		longName := strings.Repeat("a", 80)
		runner := WorkspaceRunnerName(longName)
		assert.LessOrEqual(t, len(runner), validation.DNS1123LabelMaxLength)
		assert.Empty(t, validation.IsDNS1123Label(runner))
	})

	t.Run("ActorBridgePodName stays within DNS-1123 label limit", func(t *testing.T) {
		t.Parallel()

		actor := &workspacesv1alpha1.Actor{
			Name: strings.Repeat("a", 50),
			UID:  types.UID("12345678-1234-1234-1234-123456789012"),
		}
		podName := ActorBridgePodName(actor, "My_Executor_Name")
		assert.LessOrEqual(t, len(podName), validation.DNS1123LabelMaxLength)
		assert.Empty(t, validation.IsDNS1123Label(podName))
	})

	t.Run("ActorBridgePodName handles empty UID, empty executor, and clean executor", func(t *testing.T) {
		t.Parallel()

		clean := ActorBridgePodName(&workspacesv1alpha1.Actor{Name: testActorName}, "device")
		assert.Equal(t, testActorName+"-bridge-device", clean)

		emptyExec := ActorBridgePodName(&workspacesv1alpha1.Actor{Name: testActorName}, "")
		assert.LessOrEqual(t, len(emptyExec), validation.DNS1123LabelMaxLength)
		assert.Empty(t, validation.IsDNS1123Label(emptyExec))
		assert.NotEqual(t, testActorName+"-bridge-", emptyExec)

		withUID := ActorBridgePodName(&workspacesv1alpha1.Actor{
			Name: testActorName,
			UID:  types.UID("0123abcd-89ab-cdef-0123-456789abcdef"),
		}, "device")
		assert.LessOrEqual(t, len(withUID), validation.DNS1123LabelMaxLength)
		assert.Empty(t, validation.IsDNS1123Label(withUID))
		assert.NotEqual(t, clean, withUID)
	})
}

func TestExecutorSecretName(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "dev-needy-runner", ExecutorSecretName("dev"))
}
