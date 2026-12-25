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

package workspacectrl

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const reasonDependenciesResolved = "Resolved"

// missingSecretRecheck is how long a Workspace waits before it looks for a
// missing referenced Secret again with an uncached read.
//
// NOTICE: the manager caches only Secrets that carry
// metadata.LabelSecretConsumer. A user Secret created later without that
// label makes no watch event, so it is a system the controller cannot
// watch. The recheck runs only while a referenced Secret is missing.
const missingSecretRecheck = time.Minute

// DependenciesPhase owns DependenciesReady: the ConfigMaps, Secrets,
// Repositories, and Worktrees the runtime Pod uses.
type DependenciesPhase struct{}

// NewDependenciesPhaseParams are the dependencies of DependenciesPhase: it has none.
type NewDependenciesPhaseParams struct{}

// NewDependenciesPhase returns the constructor of DependenciesPhase.
func NewDependenciesPhase() func(NewDependenciesPhaseParams) (*DependenciesPhase, error) {
	return func(NewDependenciesPhaseParams) (*DependenciesPhase, error) {
		return &DependenciesPhase{}, nil
	}
}

// Observe resolves, from the cache, the ConfigMaps, Secrets,
// services, Repositories, and Worktrees the runtime Pod uses. A missing or
// unready dependency is reported; its watch wakes the Workspace when it
// changes.
func (p *DependenciesPhase) Observe(state *workspaceState) (reconcilex.Observation, error) {
	if !state.planned {
		return reconcilex.Unknown(reconcilex.ReasonBlocked, "Waiting for the Workspace plan"), nil
	}

	err := state.ws.ResolveDependencies(state, state.Kube().Client())
	if err != nil {
		return state.blocked(err)
	}

	return reconcilex.Healthy(reasonDependenciesResolved, "Workspace dependencies are available"), nil
}

// Act labels the user Secrets the Workspace reads from the cache
// (workspaceobj.CachedUserSecretNames), so the label-filtered Secret cache
// holds them and their changes wake the Workspace. A label patch that the API
// server refuses (Forbidden or Invalid) reports SecretNotLabeled and lets the
// pass go on; any other failure is an error.
//
// NOTICE: rc labels these user Secrets instead of reading them live, as the
// Actor and WorkspaceExec controllers do. Those read a Secret's value once,
// right before a start. A Workspace checks that its Secrets exist on every
// pass and must wake when one appears or changes, so a live read would cost
// an uncached GET per Secret per pass and give no watch. The label costs one
// uncached GET and one PATCH per Secret, once. It touches only metadata.labels,
// is added only when the key is absent (a value another rc domain set is
// kept), and carries an optimistic lock.
func (p *DependenciesPhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	var labeled, missing []string

	for _, name := range workspaceobj.CachedUserSecretNames(state.raw()) {
		key := client.ObjectKey{Namespace: state.raw().Namespace, Name: name}

		secret, err := state.Get[corev1.Secret](key)
		if err != nil {
			return reconcilex.Observation{}, err
		}

		if secret == nil {
			// NOTICE: uncached read. The label-filtered cache cannot show a
			// Secret that has no label yet, so this read is the only way to
			// find it before labeling it. It runs only while the Secret is
			// missing from the cache, never in steady state.
			secret, err = state.GetLive[corev1.Secret](key)
			if err != nil {
				return reconcilex.Observation{}, err
			}

			if secret == nil {
				missing = append(missing, name)
				continue
			}

			if !configobj.HasCacheLabel(secret) {
				labeled = append(labeled, name)
			}
		}

		// NOTICE: raw patch of a Secret the Workspace does not own, so it is not a
		// child and Pass does not write it. The patch is locked on the
		// resourceVersion read, so a stale copy fails with 409, and adding the label
		// again changes nothing.
		err = configobj.LabelSecretForCache(state, state.Kube().Client(), secret, configobj.SecretConsumerWorkspaces)

		switch {
		case err == nil:
		case apierrors.IsForbidden(err) || apierrors.IsInvalid(err):
			// A refusal that lasts is an observation, not an error: an error
			// ends the pass, so Retention would never suspend or delete this
			// Workspace.
			//
			// NOTICE: neither an RBAC fix nor a change to the unlabeled Secret
			// makes a watch event here, so the label is retried at the
			// missingSecretRecheck deadline.
			state.RequeueAt(state.Now().Add(missingSecretRecheck))

			return reconcilex.Unhealthy(workspaceobj.ReasonSecretNotLabeled, "Could not add label %s to Secret %s: %s",
				metadata.LabelSecretConsumer, name, apiStatusError(err).Error()), nil
		default:
			return reconcilex.Observation{}, reconcilex.Fail(workspaceobj.ReasonSecretNotLabeled, err)
		}
	}

	if len(missing) > 0 {
		// NOTICE: see missingSecretRecheck. A new unlabeled Secret makes no
		// event in a label-filtered cache.
		state.RequeueAt(state.Now().Add(missingSecretRecheck))
	}

	if len(labeled) > 0 {
		return reconcilex.Unhealthy(workspaceobj.ReasonSecretLabeled, "Added label %s to Secret %s; waiting for the cache to show it", metadata.LabelSecretConsumer, labeled[0]), nil
	}

	return reconcilex.Observation{}, nil
}
