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

package workspaces

import (
	"context"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	processruntime "github.com/nekomeowww/rc/internal/execution"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

// historyPruneInterval spaces retention passes on one running supervisor.
const historyPruneInterval = time.Hour

// HistoryPruner applies a retention policy to one supervisor's history.
type HistoryPruner interface {
	PruneHistory(ctx context.Context, target processruntime.Target, policy processruntime.HistoryPolicy) error
}

// ActivityReader reads the work a running supervisor recorded.
type ActivityReader interface {
	LastActivity(ctx context.Context, target processruntime.Target) (processruntime.Activity, error)
}

// historyRetention tracks diagnostic pruning by Pod UID. A replacement
// runtime or controller restart permits an immediate pass.
type historyRetention struct {
	mutex  sync.Mutex
	pruned map[types.UID]time.Time
}

func (retention *historyRetention) next(uid types.UID, now time.Time) time.Duration {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	if last, seen := retention.pruned[uid]; seen && now.Sub(last) < historyPruneInterval {
		return historyPruneInterval - now.Sub(last)
	}

	return 0
}

func (retention *historyRetention) record(podUID types.UID, now time.Time) {
	retention.mutex.Lock()
	defer retention.mutex.Unlock()
	if retention.pruned == nil {
		retention.pruned = make(map[types.UID]time.Time)
	}
	// Entries of replaced runtimes age out instead of accumulating.
	for uid, at := range retention.pruned {
		if now.Sub(at) > 2*historyPruneInterval {
			delete(retention.pruned, uid)
		}
	}

	retention.pruned[podUID] = now
}

// historyTarget reads the live Pod, since names can survive replacement.
func historyTarget(ctx context.Context, reader client.Reader, key client.ObjectKey) (types.UID, processruntime.Target, error) {
	pod := new(corev1.Pod)
	err := reader.Get(ctx, key, pod)
	if err != nil {
		return "", processruntime.Target{}, client.IgnoreNotFound(err)
	}
	if pod.Status.Phase != corev1.PodRunning || !pod.DeletionTimestamp.IsZero() {
		return "", processruntime.Target{}, nil
	}

	platform, err := rcplatform.FromPod(pod)
	if err != nil {
		return "", processruntime.Target{}, err
	}

	return pod.UID, platform.ProcessTarget(pod.Namespace, pod.Name, workspaceobj.RuntimeContainerName), nil
}
