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

package hotmountctrl

import (
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/tools/cache"

	"github.com/nekomeowww/rc/internal/common/hotmount"
)

// EventHandler returns the Pod informer handler.
func (c *Controller) EventHandler() cache.ResourceEventHandler {
	return cache.ResourceEventHandlerFuncs{
		AddFunc: c.enqueuePod,
		UpdateFunc: func(_, obj any) {
			c.enqueuePod(obj)
		},
		DeleteFunc: c.enqueuePod,
	}
}

func (c *Controller) enqueuePod(obj any) {
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}

	pod, ok := obj.(*corev1.Pod)
	if !ok {
		return
	}

	if isCarrier(pod) {
		c.queue.Add(queueKey{kind: keyRelease, namespace: pod.Namespace})
		// A carrier that starts running, or a new carrier of the same
		// claims, changes what the Workspace Pods of its namespace can
		// attach.
		c.enqueueWorkspaces(pod.Namespace)
	}

	if isWorkspacePod(pod) {
		c.queue.Add(queueKey{kind: keyWorkspace, namespace: pod.Namespace, name: pod.Name})
	}
}

func (c *Controller) enqueueWorkspaces(namespace string) {
	pods, err := c.pods.Pods(namespace).List(labels.Everything())
	if err != nil {
		c.log.Error(err, "Could not list Pods", "namespace", namespace)

		return
	}

	for _, pod := range pods {
		if isWorkspacePod(pod) {
			c.queue.Add(queueKey{kind: keyWorkspace, namespace: pod.Namespace, name: pod.Name})
		}
	}
}

// EnqueueRecords queues the Pod of every loaded record, so mounts of Pods
// that went away while rc-node was down are detached.
func (c *Controller) EnqueueRecords() {
	c.busLock.Lock()
	defer c.busLock.Unlock()

	for _, record := range c.records {
		c.queue.Add(queueKey{kind: keyWorkspace, namespace: record.Namespace, name: record.Name})
		c.queue.Add(queueKey{kind: keyRelease, namespace: record.Namespace})
	}
}

func isCarrier(pod *corev1.Pod) bool {
	return pod.Labels[hotmount.CarrierLabel] == hotmount.CarrierLabelValue
}

// isWorkspacePod reports whether pod has a hot-mount bus or desired hot
// mounts.
func isWorkspacePod(pod *corev1.Pod) bool {
	if _, ok := pod.Annotations[hotmount.DesiredAnnotation]; ok {
		return true
	}

	return slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
		return v.CSI != nil && v.CSI.Driver == hotmount.DriverName
	})
}
