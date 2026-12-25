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
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/objects/workspaces/executionretention"
)

// HistoryPruneInterval spaces retention passes on one running supervisor.
const HistoryPruneInterval = time.Hour

// historyPruneTimeout bounds one call to a Supervisor.
//
// NOTICE: the Supervisor runs in the runtime or editor Pod and can be slow or
// gone, and the Pod exec under the call has no timeout of its own. A pass must
// not wait on it longer than a short request. History is diagnostic, so a call
// that times out is tried again on the next interval.
const historyPruneTimeout = 10 * time.Second

// HistoryPruner applies a retention policy to one supervisor's history.
type HistoryPruner interface {
	PruneHistory(ctx context.Context, target processwire.Target, policy processwire.HistoryPolicy) error
}

// ActivityReader reads the work a running supervisor recorded.
type ActivityReader interface {
	LastActivity(ctx context.Context, target processwire.Target) (processwire.Activity, error)
}

// HistoryRetention sends each running target's executionRetention to its
// supervisor at most once per interval. The supervisor owns its history; a
// stopped target has nothing to prune. Pass times are kept per runtime Pod, so
// a replaced runtime is pruned at once, and live in memory, so a controller
// restart prunes each running supervisor once more.
type HistoryRetention struct {
	reader client.Reader
	pruner HistoryPruner
	mutex  sync.Mutex
	pruned map[types.UID]time.Time
	clk    clock.PassiveClock
}

func NewHistoryRetention(reader client.Reader, pruner HistoryPruner, clk clock.PassiveClock) *HistoryRetention {
	if clk == nil {
		clk = clock.RealClock{}
	}

	return &HistoryRetention{
		reader: reader,
		pruner: pruner,
		pruned: make(map[types.UID]time.Time),
		clk:    clk,
	}
}

// Sync returns when the target needs its next pass. Zero means the target has
// no running runtime and needs no timed pass.
func (retention *HistoryRetention) Sync(ctx context.Context, target client.Object, podName string, policy *workspacesv1alpha1.ExecutionRetentionPolicy) time.Duration {
	if retention.pruner == nil || podName == "" || !target.GetDeletionTimestamp().IsZero() {
		return 0
	}

	pod := new(corev1.Pod)

	err := retention.reader.Get(ctx, client.ObjectKey{Namespace: target.GetNamespace(), Name: podName}, pod)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			logf.FromContext(ctx).Error(err, "Could not read runtime Pod for history retention", "pod", podName)
		}

		return 0
	}

	if pod.Status.Phase != corev1.PodRunning || !pod.DeletionTimestamp.IsZero() {
		return 0
	}

	now := retention.clk.Now()
	retention.mutex.Lock()
	last, seen := retention.pruned[pod.UID]
	retention.mutex.Unlock()

	if seen && now.Sub(last) < HistoryPruneInterval {
		return HistoryPruneInterval - now.Sub(last)
	}

	PruneSupervisorHistory(ctx, retention.pruner, target, pod, policy)

	retention.mutex.Lock()
	// Entries of replaced runtimes age out instead of accumulating.
	for uid, at := range retention.pruned {
		if now.Sub(at) > 2*HistoryPruneInterval {
			delete(retention.pruned, uid)
		}
	}

	retention.pruned[pod.UID] = now
	retention.mutex.Unlock()

	return HistoryPruneInterval
}

// PruneSupervisorHistory sends policy to the Supervisor of pod, which runs
// target. Workspace runtimes and WorkspaceEnvironment editors both use it. It
// waits at most 10 seconds for the Supervisor.
//
// NOTICE: an unreachable Supervisor is an observation, not an error: a
// runtime Pod without the rc-kube container (for example one an older
// manager created) or a failed exec skips this call, and the caller tries
// again after one interval. History is diagnostic, so it never fails or
// floods a reconcile.
func PruneSupervisorHistory(ctx context.Context, pruner HistoryPruner, target client.Object, pod *corev1.Pod, policy *workspacesv1alpha1.ExecutionRetentionPolicy) {
	log := logf.FromContext(ctx).V(1).WithValues("pod", pod.Name)

	if !slices.ContainsFunc(pod.Spec.Containers, func(container corev1.Container) bool { return container.Name == RuntimeContainerName }) {
		log.Info("Skipped process history pruning: runtime Pod has no Supervisor container", "container", RuntimeContainerName)
		return
	}

	platform, err := podspec.FromPod(pod)
	if err != nil {
		log.Info("Skipped process history pruning: runtime platform could not be resolved", "error", err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(ctx, historyPruneTimeout)
	defer cancel()

	err = pruner.PruneHistory(ctx, platform.ProcessTarget(target.GetNamespace(), pod.Name, RuntimeContainerName), executionretention.Policy(policy))
	if err != nil {
		log.Info("Skipped process history pruning: Supervisor could not be reached", "error", err.Error())
	}
}
