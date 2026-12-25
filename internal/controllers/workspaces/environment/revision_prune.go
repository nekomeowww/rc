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

package environmentctrl

import (
	"fmt"

	"github.com/samber/lo"
	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentrevision"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// pruneRevisions collects the revisions beyond the newest three, and the
// blank revision once it is not current, unless a Workspace pins them: it
// deletes their ConfigMaps and the PVCs no kept revision shares, and removes
// them from status.revisions.
func pruneRevisions(pass *environmentPass) (reconcilex.Observation, error) {
	env := pass.Object()
	if env.Status.CurrentRevision != pass.persistedRevision {
		// A phase promoted a revision in this pass. Until status records it,
		// the previous current revision is the one Workspaces clone and the
		// one a failed status write leaves current. The watch event of the
		// status write starts the pass that collects.
		return reconcilex.Observation{}, nil
	}

	if !environmentrevision.HasCandidates(env.Status) {
		return reconcilex.Observation{}, nil
	}

	workspaces, err := pass.List[workspacesv1alpha1.WorkspaceList](client.InNamespace(env.Namespace), WorkspaceReferenceIndex.Matching(env.Name))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	collection := environmentrevision.SelectCollected(env.Status, pinnedRevisions(env.Name, workspaces.Items))
	if len(collection.Collected) == 0 {
		return reconcilex.Observation{}, nil
	}

	// NOTICE: uncached read right before deleting revisions, which cannot be
	// undone. A Workspace that pinned a revision after the cache last saw it
	// would lose the volume it clones. The API server does not serve the
	// reference index, so this lists the namespace's Workspaces.
	live, err := pass.ListLive[workspacesv1alpha1.WorkspaceList](client.InNamespace(env.Namespace))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	collection = environmentrevision.SelectCollected(env.Status, pinnedRevisions(env.Name, live.Items))
	if len(collection.Collected) == 0 {
		return reconcilex.Observation{}, nil
	}

	for _, entry := range collection.Collected {
		if entry.EnvSpecRef != nil {
			err = deleteOwned[corev1.ConfigMap](pass, entry.EnvSpecRef.Name)
			if err != nil {
				return reconcilex.Observation{}, fmt.Errorf("delete revision %d ConfigMap: %w", entry.Revision, err)
			}
		}

		if collection.DeletesClaim(entry) {
			err = deleteOwned[corev1.PersistentVolumeClaim](pass, entry.VolumeClaimName)
			if err != nil {
				return reconcilex.Observation{}, fmt.Errorf("delete revision %d PersistentVolumeClaim: %w", entry.Revision, err)
			}
		}
	}

	env.Status.Revisions = collection.Kept

	logf.FromContext(pass).Info("Collected WorkspaceEnvironment revisions", "revisions", lo.Map(collection.Collected, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) int64 {
		return entry.Revision
	}))

	return reconcilex.Observation{}, nil
}

// pinnedRevisions returns the revisions of the Environment named name that
// workspaces pin in status.environments.
func pinnedRevisions(name string, workspaces []workspacesv1alpha1.Workspace) set.Set[int64] {
	pinned := make(set.Set[int64])

	for index := range workspaces {
		for _, pin := range workspaces[index].Status.Environments {
			if pin.Name == name {
				pinned.Insert(pin.Revision)
			}
		}
	}

	return pinned
}
