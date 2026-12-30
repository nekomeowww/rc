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

package rcnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/workqueue"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
)

// NOTICE: rc-node is a node agent, not a controller-runtime controller. A
// detached mount's guest view and the processes that hold its file system
// are not Kubernetes objects, so no watch reports when they go away; rc-node
// re-checks them on a bounded local timer.
const (
	recheckBaseDelay = time.Second
	recheckMaxDelay  = 30 * time.Second
	// execTimeout bounds one revalidation in the Workspace container.
	execTimeout = 10 * time.Second
	// apiTimeout bounds one Kubernetes API call of a pass, which holds the
	// bus lock (see the NOTICE on statusTimeout).
	apiTimeout = 30 * time.Second
)

type keyKind int

const (
	// keyWorkspace is a Workspace runtime Pod by namespace and name.
	keyWorkspace keyKind = iota
	// keyRelease is the carrier release check of a namespace.
	keyRelease
)

type queueKey struct {
	kind      keyKind
	namespace string
	name      string
}

// controller reconciles the hot mounts of the Workspace Pods on one node and
// releases terminating carrier Pods.
type controller struct {
	log        logr.Logger
	nodeName   string
	kubeletDir string
	procRoot   string
	client     kubernetes.Interface
	pods       corelisters.PodLister
	mounts     hostmount.Mounter
	cri        containerRuntime
	recorder   events.EventRecorder
	store      *nodestate.RecordStore
	queue      workqueue.TypedRateLimitingInterface[queueKey]
	recheck    workqueue.TypedRateLimiter[queueKey]

	// busLock is shared with the CSI node service. It is held for a whole
	// reconcile pass and guards records and released.
	busLock *nodestate.BusLock
	records map[types.UID]*nodestate.PodRecord
	// released maps the carrier Pods rc-node released to their namespace.
	released map[types.UID]string
}

// controllerConfig holds what newController needs.
type controllerConfig struct {
	log        logr.Logger
	nodeName   string
	kubeletDir string
	procRoot   string
	client     kubernetes.Interface
	pods       corelisters.PodLister
	mounts     hostmount.Mounter
	cri        containerRuntime
	recorder   events.EventRecorder
	store      *nodestate.RecordStore
	busLock    *nodestate.BusLock
}

func newController(cfg controllerConfig) (*controller, error) {
	records, err := cfg.store.Load()
	if err != nil {
		return nil, err
	}

	return &controller{
		log:        cfg.log,
		nodeName:   cfg.nodeName,
		kubeletDir: cfg.kubeletDir,
		procRoot:   cfg.procRoot,
		client:     cfg.client,
		pods:       cfg.pods,
		mounts:     cfg.mounts,
		cri:        cfg.cri,
		recorder:   cfg.recorder,
		store:      cfg.store,
		queue: workqueue.NewTypedRateLimitingQueueWithConfig(
			workqueue.DefaultTypedControllerRateLimiter[queueKey](),
			workqueue.TypedRateLimitingQueueConfig[queueKey]{Name: "rc-node"},
		),
		recheck:  workqueue.NewTypedItemExponentialFailureRateLimiter[queueKey](recheckBaseDelay, recheckMaxDelay),
		busLock:  cfg.busLock,
		records:  records,
		released: make(map[types.UID]string),
	}, nil
}

// eventHandler returns the Pod informer handler.
func (c *controller) eventHandler() cache.ResourceEventHandler {
	return cache.ResourceEventHandlerFuncs{
		AddFunc: c.enqueuePod,
		UpdateFunc: func(_, obj any) {
			c.enqueuePod(obj)
		},
		DeleteFunc: c.enqueuePod,
	}
}

func (c *controller) enqueuePod(obj any) {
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

func (c *controller) enqueueWorkspaces(namespace string) {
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

// enqueueRecords queues the Pod of every loaded record, so mounts of Pods
// that went away while rc-node was down are detached.
func (c *controller) enqueueRecords() {
	c.busLock.Lock()
	defer c.busLock.Unlock()

	for _, record := range c.records {
		c.queue.Add(queueKey{kind: keyWorkspace, namespace: record.Namespace, name: record.Name})
		c.queue.Add(queueKey{kind: keyRelease, namespace: record.Namespace})
	}
}

// run processes the queue until ctx ends. It runs one worker, so passes of
// one Pod never overlap.
func (c *controller) run(ctx context.Context) {
	go func() {
		<-ctx.Done()
		c.queue.ShutDown()
	}()

	for c.processNext(ctx) {
	}
}

func (c *controller) processNext(ctx context.Context) bool {
	key, quit := c.queue.Get()
	if quit {
		return false
	}
	defer c.queue.Done(key)

	recheck, err := c.reconcile(ctx, key)
	if err != nil {
		c.log.Error(err, "Could not reconcile hot mounts", "namespace", key.namespace, "name", key.name)
		c.queue.AddRateLimited(key)

		return true
	}

	c.queue.Forget(key)

	if recheck {
		c.queue.AddAfter(key, c.recheck.When(key))
	} else {
		c.recheck.Forget(key)
	}

	return true
}

// reconcile runs one pass for key. recheck asks for a pass on the local
// timer because something no watch reports is pending.
func (c *controller) reconcile(ctx context.Context, key queueKey) (bool, error) {
	c.busLock.Lock()
	defer c.busLock.Unlock()

	if key.kind == keyRelease {
		return false, c.releaseCarriers(key.namespace)
	}

	pod, err := c.pods.Pods(key.namespace).Get(key.name)
	if apierrors.IsNotFound(err) {
		pod = nil
	} else if err != nil {
		return false, fmt.Errorf("get Pod %s/%s: %w", key.namespace, key.name, err)
	}

	var (
		recheck bool
		errs    []error
	)

	// Records of an earlier Pod with the same name, or of a Pod that is
	// gone, only detach.
	for _, uid := range c.recordUIDs(key.namespace, key.name) {
		if pod != nil && pod.UID == uid {
			continue
		}

		pass := c.newPass(ctx, nil, c.records[uid])
		err := pass.sync()
		recheck = recheck || pass.recheck

		errs = append(errs, err)
	}

	if pod != nil {
		record, ok := c.records[pod.UID]
		if !ok {
			record = nodestate.NewPodRecord(pod.UID, pod.Namespace, pod.Name)
		}

		pass := c.newPass(ctx, pod, record)
		err := pass.sync()
		recheck = recheck || pass.recheck

		errs = append(errs, err)
	}

	return recheck, errors.Join(errs...)
}

func (c *controller) recordUIDs(namespace, name string) []types.UID {
	var uids []types.UID

	for uid, record := range c.records {
		if record.Namespace == namespace && record.Name == name {
			uids = append(uids, uid)
		}
	}

	slices.Sort(uids)

	return uids
}

// saveRecord persists record and tracks it in memory; a record without
// attachments is forgotten.
func (c *controller) saveRecord(record *nodestate.PodRecord) error {
	err := c.store.Save(record)
	if err != nil {
		return err
	}

	if len(record.Attachments) == 0 {
		delete(c.records, record.UID)
	} else {
		c.records[record.UID] = record
	}

	return nil
}

// claimInUse reports whether any attachment on the node still uses the
// claim, in any state.
func (c *controller) claimInUse(namespace, claimName string) bool {
	for _, record := range c.records {
		if record.Namespace != namespace {
			continue
		}

		for _, a := range record.Attachments {
			if a.ClaimName == claimName {
				return true
			}
		}
	}

	return false
}

// treeAttached reports whether an attachment other than except still
// attaches the file system on device.
func (c *controller) treeAttached(except *nodestate.Attachment) bool {
	for _, record := range c.records {
		for _, a := range record.Attachments {
			if a != except && a.HasDevice && a.State != nodestate.StateDetached && sharesTree(a, except) {
				return true
			}
		}
	}

	return false
}

// sharesTree reports whether two attachments use the same device and one
// volume root contains the other, so the holders of one are holders of the
// other.
func sharesTree(a, b *nodestate.Attachment) bool {
	return a.Device == b.Device && (withinRoot(a.DeviceRoot, b.DeviceRoot) || withinRoot(b.DeviceRoot, a.DeviceRoot))
}

// withinRoot reports whether path is root or below it. An empty root is the
// whole file system.
func withinRoot(path, root string) bool {
	return root == "" || root == "/" || path == root || strings.HasPrefix(path, root+"/")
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
