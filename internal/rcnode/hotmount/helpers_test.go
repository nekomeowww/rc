//go:build !windows

// NOTICE: rc-node runs only on Linux nodes, and these tests use Linux host
// paths such as /var/lib/kubelet, which filepath.IsAbs rejects on Windows.
// They run everywhere else, so they stay fast on macOS development machines.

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
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/events"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount/hostmounttest"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
)

const (
	testKubeletDir = "/kubelet"
	testNamespace  = "team"
	testPodName    = "workspace"
	testPodUID     = types.UID("pod-uid")
	testClaim      = "claim-1"
	testPV         = "pv-1"
	testDevice     = hostmounttest.Device
	testPID        = 1234
	testNode       = "node-a"
	testVolumeID   = "csi-0123"
	testMountPath  = "src"
	testWorktree   = "wt-1"
)

var (
	testWorkspaceBus = testKubeletDir + "/pods/pod-uid/volumes/kubernetes.io~csi/" + hotmount.WorkspaceVolume + "/mount"
	testRootsBus     = testKubeletDir + "/pods/pod-uid/volumes/kubernetes.io~csi/" + hotmount.RootsVolume + "/mount"
)

func carrierSource(carrierUID types.UID) string {
	return testKubeletDir + "/pods/" + string(carrierUID) + "/volumes/kubernetes.io~csi/" + testPV + "/mount"
}

// fakeCRI records ExecSync calls.
type fakeCRI struct {
	mu      sync.Mutex
	execs   [][]string
	execIn  []string
	execErr error
	// block, when set, runs at the start of every ExecSync, outside mu.
	block func()
}

func (r *fakeCRI) ContainerPID(context.Context, string) (int, error) {
	return testPID, nil
}

func (r *fakeCRI) ExecSync(_ context.Context, containerID string, cmd []string, _ time.Duration) (ExecResult, error) {
	if r.block != nil {
		r.block()
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.execs = append(r.execs, cmd)
	r.execIn = append(r.execIn, containerID)

	return ExecResult{}, r.execErr
}

// testEnv is a controller with fake Kubernetes, mounts, and CRI.
type testEnv struct {
	t        *testing.T
	ctrl     *Controller
	client   *fake.Clientset
	indexer  cache.Indexer
	mounts   *hostmounttest.Mounter
	cri      *fakeCRI
	recorder *events.FakeRecorder
	stateDir string
}

func newTestEnv(t *testing.T, mounts *hostmounttest.Mounter, objects ...*corev1.Pod) *testEnv {
	t.Helper()

	client := fake.NewClientset(
		&corev1.PersistentVolumeClaim{
			Namespace: testNamespace, Name: testClaim,
			Spec: corev1.PersistentVolumeClaimSpec{VolumeName: testPV},
		},
		&corev1.PersistentVolume{
			Name: testPV,
			Spec: corev1.PersistentVolumeSpec{
				PersistentVolumeSource: corev1.PersistentVolumeSource{
					CSI: &corev1.CSIPersistentVolumeSource{Driver: "csi.example.com", VolumeHandle: "handle-1"},
				},
			},
		},
	)
	indexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	env := &testEnv{
		t:        t,
		client:   client,
		indexer:  indexer,
		mounts:   mounts,
		cri:      &fakeCRI{},
		recorder: events.NewFakeRecorder(100),
		stateDir: t.TempDir(),
	}

	for _, pod := range objects {
		env.addPod(pod)
	}

	env.ctrl = env.newController()

	return env
}

func (e *testEnv) newController() *Controller {
	e.t.Helper()

	store, err := nodestate.NewRecordStore(e.stateDir)
	require.NoError(e.t, err)

	ctrl, err := New(Config{
		Log:        logr.Discard(),
		NodeName:   testNode,
		KubeletDir: testKubeletDir,
		ProcRoot:   e.procRoot(),
		Client:     e.client,
		Pods:       corelisters.NewPodLister(e.indexer),
		Mounts:     e.mounts,
		Runtime:    e.cri,
		Recorder:   e.recorder,
		Store:      store,
		BusLock:    new(nodestate.BusLock),
	})
	require.NoError(e.t, err)

	return ctrl
}

// loadRecords reads the Pod records the controller saved.
func (e *testEnv) loadRecords() map[types.UID]*nodestate.PodRecord {
	e.t.Helper()

	store, err := nodestate.NewRecordStore(e.stateDir)
	require.NoError(e.t, err)

	records, err := store.Load()
	require.NoError(e.t, err)

	return records
}

// procRoot holds <pid>/ns/user for the fake runtime container.
func (e *testEnv) procRoot() string {
	root := filepath.Join(e.stateDir, "proc")
	require.NoError(e.t, os.MkdirAll(filepath.Join(root, "1234", "ns"), 0o755))
	require.NoError(e.t, os.WriteFile(filepath.Join(root, "1234", "ns", "user"), nil, 0o600))

	return root
}

func (e *testEnv) addPod(pod *corev1.Pod) {
	e.t.Helper()

	_, err := e.client.CoreV1().Pods(pod.Namespace).Create(e.t.Context(), pod, metav1.CreateOptions{})
	require.NoError(e.t, err)
	require.NoError(e.t, e.indexer.Add(pod))
}

// updatePod changes a Pod in the API and the lister.
func (e *testEnv) updatePod(name string, change func(pod *corev1.Pod)) {
	e.t.Helper()

	pod := e.pod(name)
	change(pod)

	_, err := e.client.CoreV1().Pods(pod.Namespace).Update(e.t.Context(), pod, metav1.UpdateOptions{})
	require.NoError(e.t, err)
	require.NoError(e.t, e.indexer.Update(pod))
}

func (e *testEnv) deletePod(name string) {
	e.t.Helper()

	pod := e.pod(name)
	require.NoError(e.t, e.client.CoreV1().Pods(testNamespace).Delete(e.t.Context(), name, metav1.DeleteOptions{}))
	require.NoError(e.t, e.indexer.Delete(pod))
}

func (e *testEnv) pod(name string) *corev1.Pod {
	e.t.Helper()

	pod, err := e.client.CoreV1().Pods(testNamespace).Get(e.t.Context(), name, metav1.GetOptions{})
	require.NoError(e.t, err)

	return pod
}

// reconcile runs one pass for the Workspace Pod, then copies the patched
// status into the lister, as the informer would.
func (e *testEnv) reconcile() (bool, error) {
	e.t.Helper()

	recheck, err := e.ctrl.reconcile(e.t.Context(), queueKey{kind: keyWorkspace, namespace: testNamespace, name: testPodName})

	pod, getErr := e.client.CoreV1().Pods(testNamespace).Get(e.t.Context(), testPodName, metav1.GetOptions{})
	if getErr == nil {
		require.NoError(e.t, e.indexer.Update(pod))
	}

	return recheck, err
}

func (e *testEnv) release() error {
	e.t.Helper()

	_, err := e.ctrl.reconcile(e.t.Context(), queueKey{kind: keyRelease, namespace: testNamespace})

	return err
}

// condition returns the Workspace Pod condition of m.
func (e *testEnv) condition(m hotmount.Mount) (corev1.PodCondition, bool) {
	e.t.Helper()

	for _, condition := range e.pod(testPodName).Status.Conditions {
		if string(condition.Type) == m.ConditionType() {
			return condition, true
		}
	}

	return corev1.PodCondition{}, false
}

func (e *testEnv) setDesired(mounts ...hotmount.Mount) {
	e.t.Helper()

	encoded, err := hotmount.Encode(hotmount.Desired{Mounts: mounts})
	require.NoError(e.t, err)

	e.updatePod(testPodName, func(pod *corev1.Pod) {
		pod.Annotations[hotmount.DesiredAnnotation] = encoded
	})
}

func testMount() hotmount.Mount {
	return hotmount.Mount{
		Name:      testMountPath,
		Worktree:  testWorktree,
		ClaimName: testClaim,
		Path:      testMountPath,
		Carrier:   "carrier-a",
		Volume:    testWorktree,
	}
}

func workspacePod(mounts ...hotmount.Mount) *corev1.Pod {
	encoded, err := hotmount.Encode(hotmount.Desired{Mounts: mounts})
	if err != nil {
		panic(err)
	}

	bus := func(name, role string) corev1.Volume {
		return corev1.Volume{
			Name: name,
			CSI: &corev1.CSIVolumeSource{
				Driver: hotmount.DriverName,
				VolumeAttributes: map[string]string{
					hotmount.AttributeRole: role,
					hotmount.AttributeUID:  "1000",
					hotmount.AttributeGID:  "1000",
				},
			},
		}
	}

	return &corev1.Pod{
		Namespace:   testNamespace,
		Name:        testPodName,
		UID:         testPodUID,
		Annotations: map[string]string{hotmount.DesiredAnnotation: encoded},
		Spec: corev1.PodSpec{
			NodeName: testNode,
			Volumes: []corev1.Volume{
				bus(hotmount.WorkspaceVolume, hotmount.RoleWorkspace),
				bus(hotmount.RootsVolume, hotmount.RoleRoots),
			},
			Containers: []corev1.Container{
				{
					Name:         podmanifest.RuntimeContainerName,
					VolumeMounts: busMounts(),
				},
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:        podmanifest.RuntimeContainerName,
					ContainerID: "containerd://ctr-1",
					State:       corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				},
			},
		},
	}
}

// busMounts mounts both bus volumes where the manager mounts them.
func busMounts() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		{
			Name:      hotmount.WorkspaceVolume,
			MountPath: hotmount.WorkspaceMountPath,
		},
		{
			Name:      hotmount.RootsVolume,
			MountPath: hotmount.RootsMountPath,
		},
	}
}

func carrierPod(name string, uid types.UID, claims ...string) *corev1.Pod {
	volumes := make([]corev1.Volume, 0, len(claims))
	for _, claim := range claims {
		volumes = append(volumes, corev1.Volume{
			Name:                  "wt-1",
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim},
		})
	}

	return &corev1.Pod{
		Namespace: testNamespace,
		Name:      name,
		UID:       uid,
		Labels:    map[string]string{hotmount.CarrierLabel: hotmount.CarrierLabelValue},
		Spec: corev1.PodSpec{
			NodeName: testNode,
			Volumes:  volumes,
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
}
