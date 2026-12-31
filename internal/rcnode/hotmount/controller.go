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
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/workqueue"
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

// Controller reconciles the hot mounts of the Workspace Pods on one node and
// releases terminating carrier Pods.
type Controller struct {
	log        logr.Logger
	nodeName   string
	kubeletDir string
	client     kubernetes.Interface
	pods       corelisters.PodLister
	host       host
	recorder   events.EventRecorder
	store      *nodestate.RecordStore
	queue      workqueue.TypedRateLimitingInterface[queueKey]
	recheck    workqueue.TypedRateLimiter[queueKey]

	// mu guards records and released. It is held for a whole reconcile
	// pass; the CSI node service never takes it.
	mu      sync.Mutex
	records map[types.UID]*nodestate.PodRecord
	// released maps the carrier Pods rc-node released to their namespace.
	released map[types.UID]string
}

// Config configures a Controller.
type Config struct {
	Log logr.Logger
	// NodeName is the node whose Pods the Controller reconciles.
	NodeName string
	// KubeletDir is the kubelet root directory, at the same path as on the
	// host.
	KubeletDir string
	// ProcRoot is the node's /proc; rc-node runs with hostPID.
	ProcRoot string
	Client   kubernetes.Interface
	// Pods lists the Pods of the node.
	Pods     corelisters.PodLister
	Mounts   hostmount.Mounter
	Runtime  ContainerRuntime
	Recorder events.EventRecorder
	Store    *nodestate.RecordStore
	// BusLock is shared with the CSI node service.
	BusLock *nodestate.BusLock
}

// New loads the records of earlier runs and returns a Controller that
// resumes from them.
func New(cfg Config) (*Controller, error) {
	records, err := cfg.Store.Load()
	if err != nil {
		return nil, err
	}

	// Only the records survive a node reboot. Let resumeAttach
	// check each wanted mount before reporting it as attached again.
	for _, record := range records {
		for _, a := range record.Attachments {
			if a.State == nodestate.StateAttached {
				a.State = nodestate.StateAttaching
			}
		}
	}

	return &Controller{
		log:        cfg.Log,
		nodeName:   cfg.NodeName,
		kubeletDir: cfg.KubeletDir,
		client:     cfg.Client,
		pods:       cfg.Pods,
		host: host{
			mounts:   cfg.Mounts,
			runtime:  cfg.Runtime,
			procRoot: cfg.ProcRoot,
			busLock:  cfg.BusLock,
		},
		recorder: cfg.Recorder,
		store:    cfg.Store,
		queue: workqueue.NewTypedRateLimitingQueueWithConfig(
			workqueue.DefaultTypedControllerRateLimiter[queueKey](),
			workqueue.TypedRateLimitingQueueConfig[queueKey]{Name: "rc-node"},
		),
		recheck:  workqueue.NewTypedItemExponentialFailureRateLimiter[queueKey](recheckBaseDelay, recheckMaxDelay),
		records:  records,
		released: make(map[types.UID]string),
	}, nil
}

// Run processes the queue until ctx ends. It runs one worker, so passes of
// one Pod never overlap.
func (c *Controller) Run(ctx context.Context) {
	go func() {
		<-ctx.Done()
		c.queue.ShutDown()
	}()

	for c.processNext(ctx) {
	}
}

func (c *Controller) processNext(ctx context.Context) bool {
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
func (c *Controller) reconcile(ctx context.Context, key queueKey) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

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
		passRecheck, err := pass.sync()
		recheck = recheck || passRecheck

		errs = append(errs, err)
	}

	if pod != nil {
		record, ok := c.records[pod.UID]
		if !ok {
			record = nodestate.NewPodRecord(pod.UID, pod.Namespace, pod.Name)
		}

		pass := c.newPass(ctx, pod, record)
		passRecheck, err := pass.sync()
		recheck = recheck || passRecheck

		errs = append(errs, err)
	}

	return recheck, errors.Join(errs...)
}

func (c *Controller) recordUIDs(namespace, name string) []types.UID {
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
func (c *Controller) saveRecord(record *nodestate.PodRecord) error {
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
func (c *Controller) claimInUse(namespace, claimName string) bool {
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
func (c *Controller) treeAttached(except *nodestate.Attachment) bool {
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
