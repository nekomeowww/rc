package bench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	toolscache "k8s.io/client-go/tools/cache"
)

// Labels the manager sets on the Pods it creates for a Workspace. The
// benchmark keeps its own copies so it does not import the controller.
// Source: apis/kubernetes/metadata/zz_generated.metadata.go (LabelWorkspace,
// LabelHotMountHelper, LabelHotMountCleanup).
const (
	workspaceLabel        = "workspaces.rc.ayaka.io/workspace"
	hotMountHelperLabel   = "workspaces.rc.ayaka.io/hot-mount-helper"
	hotMountCleanupLabel  = "workspaces.rc.ayaka.io/hot-mount-cleanup"
	workspaceOwnerKind    = "Workspace"
	workspaceOwnerGroupV1 = "workspaces.rc.ayaka.io/v1alpha1"
)

// PodRecord is what the Pod watch saw of one runtime Pod.
type PodRecord struct {
	Name      string
	UID       string
	Workspace string
	// Created, Ready, Deleting, and Gone are the bench host's observation
	// times. Ready, Deleting, and Gone are zero until observed.
	Created  time.Time
	Ready    time.Time
	Deleting time.Time
	Gone     time.Time
}

// Overlap records two runtime Pods of one Workspace that existed at once.
type Overlap struct {
	Workspace string    `json:"workspace"`
	Pods      []string  `json:"pods"`
	At        time.Time `json:"at"`
}

// PodWatch watches the runtime Pods of one namespace. It records when each
// Pod appears, turns Ready, starts terminating, and is gone, and it records
// every moment at which one Workspace had two runtime Pods.
//
// NOTICE: a watch delivers events in resourceVersion order, so an Add of a
// second Pod seen before the Delete of the first means both Pods existed in
// etcd at the same time, terminating or not.
type PodWatch struct {
	mu       sync.Mutex
	records  map[string]*PodRecord // by Pod UID
	live     map[string][]string   // Workspace name -> UIDs of Pods that exist
	overlaps []Overlap
}

// StartPodWatch starts a Pod informer in namespace and waits for its first
// sync. It stops when ctx ends.
func StartPodWatch(ctx context.Context, client kubernetes.Interface, namespace string) (*PodWatch, error) {
	watch := &PodWatch{
		records: map[string]*PodRecord{},
		live:    map[string][]string{},
	}

	factory := informers.NewSharedInformerFactoryWithOptions(client, 0, informers.WithNamespace(namespace),
		informers.WithTweakListOptions(func(options *metav1.ListOptions) {
			options.LabelSelector = workspaceLabel
		}))
	informer := factory.Core().V1().Pods().Informer()

	_, err := informer.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj any) { watch.observe(obj, false) },
		UpdateFunc: func(_, obj any) { watch.observe(obj, false) },
		DeleteFunc: func(obj any) { watch.observe(obj, true) },
	})
	if err != nil {
		return nil, fmt.Errorf("add Pod event handler: %w", err)
	}

	factory.Start(ctx.Done())

	if !toolscache.WaitForCacheSync(ctx.Done(), informer.HasSynced) {
		return nil, errors.New("pod informer did not sync")
	}

	return watch, nil
}

// isRuntimePod reports whether pod is a Workspace runtime Pod: it carries the
// Workspace label, is controlled by a Workspace, and is not a hot-mount helper.
func isRuntimePod(pod *corev1.Pod) bool {
	if pod.Labels[workspaceLabel] == "" || pod.Labels[hotMountHelperLabel] != "" || pod.Labels[hotMountCleanupLabel] != "" {
		return false
	}

	owner := metav1.GetControllerOf(pod)

	return owner != nil && owner.Kind == workspaceOwnerKind && owner.APIVersion == workspaceOwnerGroupV1
}

func podReady(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}

	return false
}

// Overlaps returns every observed moment at which one Workspace had two
// runtime Pods.
func (w *PodWatch) Overlaps() []Overlap {
	w.mu.Lock()
	defer w.mu.Unlock()

	return slices.Clone(w.overlaps)
}

// Live returns the runtime Pod names that exist for workspace.
func (w *PodWatch) Live(workspace string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.namesLocked(w.live[workspace])
}

// Records returns every runtime Pod of workspace that the watch saw.
func (w *PodWatch) Records(workspace string) []PodRecord {
	w.mu.Lock()
	defer w.mu.Unlock()

	var records []PodRecord

	for _, record := range w.records {
		if record.Workspace == workspace {
			records = append(records, *record)
		}
	}

	slices.SortFunc(records, func(a, b PodRecord) int { return a.Created.Compare(b.Created) })

	return records
}

func (w *PodWatch) observe(obj any, deleted bool) {
	now := time.Now()

	if tombstone, ok := obj.(toolscache.DeletedFinalStateUnknown); ok {
		obj = tombstone.Obj
	}

	pod, ok := obj.(*corev1.Pod)
	if !ok || !isRuntimePod(pod) {
		return
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	uid := string(pod.UID)
	workspace := pod.Labels[workspaceLabel]

	record, known := w.records[uid]
	if !known {
		record = &PodRecord{Name: pod.Name, UID: uid, Workspace: workspace, Created: now}
		w.records[uid] = record

		w.live[workspace] = append(w.live[workspace], uid)
		if len(w.live[workspace]) > 1 {
			w.overlaps = append(w.overlaps, Overlap{Workspace: workspace, Pods: w.namesLocked(w.live[workspace]), At: now})
		}
	}

	if record.Ready.IsZero() && podReady(pod) {
		record.Ready = now
	}

	if record.Deleting.IsZero() && pod.DeletionTimestamp != nil {
		record.Deleting = now
	}

	if deleted {
		record.Gone = now
		w.live[workspace] = slices.DeleteFunc(w.live[workspace], func(live string) bool { return live == uid })
	}
}

func (w *PodWatch) namesLocked(uids []string) []string {
	names := make([]string, 0, len(uids))
	for _, uid := range uids {
		names = append(names, w.records[uid].Name+"("+uid+")")
	}

	return names
}
