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

package rcnode

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	"github.com/nekomeowww/rc/pkg/safemount"
)

const (
	testKubeletDir = "/kubelet"
	testNamespace  = "team"
	testPodName    = "workspace"
	testPodUID     = types.UID("pod-uid")
	testClaim      = "claim-1"
	testPV         = "pv-1"
	testDevice     = uint64(42)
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

// fakeMount is a mount the fake mounter attached.
type fakeMount struct {
	source   string
	readOnly bool
	idmap    string
}

type fakeMkdir struct {
	uid int
	gid int
}

// fakeMounter models mount points, attaches, and holders in memory.
type fakeMounter struct {
	mu          sync.Mutex
	mountPoints map[string]bool
	attached    map[string]fakeMount
	attaches    int
	mkdirs      map[string]fakeMkdir
	files       map[string][]byte
	removed     []string
	detached    []string
	holders     map[uint64][]holder
	// holderTrees are the trees FindHolders was asked about.
	holderTrees []string
	// failBeneath fails OpenBeneath of the path, like a planted symlink.
	failBeneath map[string]error
	// failDetach fails DetachBeneath of the path.
	failDetach map[string]error
	// failAttach fails AttachTo at the path.
	failAttach map[string]error
	// moveBeforeAttach renames a mount point to another path between its
	// creation and AttachTo, like a tenant that owns the bus.
	moveBeforeAttach map[string]string
}

func newFakeMounter(mountPoints ...string) *fakeMounter {
	m := &fakeMounter{
		mountPoints:      make(map[string]bool),
		attached:         make(map[string]fakeMount),
		mkdirs:           make(map[string]fakeMkdir),
		files:            make(map[string][]byte),
		holders:          make(map[uint64][]holder),
		failBeneath:      make(map[string]error),
		failDetach:       make(map[string]error),
		failAttach:       make(map[string]error),
		moveBeforeAttach: make(map[string]string),
	}
	for _, p := range mountPoints {
		m.mountPoints[p] = true
	}

	return m
}

func (m *fakeMounter) OpenRoot(path string) (dirHandle, error) {
	return &fakeDir{m: m, path: path}, nil
}

func (m *fakeMounter) CloneTree(src dirHandle) (treeHandle, error) {
	return &fakeTree{m: m, source: src.(*fakeDir).path}, nil
}

func (m *fakeMounter) FindHolders(device uint64, root string) ([]holder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.holderTrees = append(m.holderTrees, root)

	return m.holders[device], nil
}

func (m *fakeMounter) MountPoints(path string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var points []string

	for p := range m.mountPoints {
		if p == path || strings.HasPrefix(p, path+"/") {
			points = append(points, p)
		}
	}

	slices.Sort(points)

	return points, nil
}

func (m *fakeMounter) isMounted(path string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.mountPoints[path]
}

type fakeDir struct {
	m    *fakeMounter
	path string
}

func (d *fakeDir) Close() error {
	return nil
}

func (d *fakeDir) OpenBeneath(rel string) (dirHandle, error) {
	full := filepath.Join(d.path, rel)
	err := d.m.failBeneath[full]
	if err != nil {
		return nil, err
	}

	return &fakeDir{m: d.m, path: full}, nil
}

func (d *fakeDir) MkdirAllBeneath(rel string, _ os.FileMode, uid, gid int) (dirHandle, error) {
	full := filepath.Join(d.path, rel)

	d.m.mu.Lock()
	d.m.mkdirs[full] = fakeMkdir{uid: uid, gid: gid}
	d.m.mu.Unlock()

	return &fakeDir{m: d.m, path: full}, nil
}

func (d *fakeDir) WriteFileBeneath(rel string, data []byte, _ os.FileMode) error {
	d.m.mu.Lock()
	defer d.m.mu.Unlock()

	d.m.files[filepath.Join(d.path, rel)] = data

	return nil
}

func (d *fakeDir) Device() (uint64, error) {
	return testDevice, nil
}

// PathInFilesystem returns the path of the directory, so every fake volume
// is its own tree of the one fake device.
func (d *fakeDir) PathInFilesystem() (string, error) {
	return d.path, nil
}

func (d *fakeDir) DetachBeneath(rel string) error {
	full := filepath.Join(d.path, rel)

	d.m.mu.Lock()
	defer d.m.mu.Unlock()

	err := d.m.failDetach[full]
	if err != nil {
		return err
	}

	if !d.m.mountPoints[full] {
		return safemount.ErrNotMountPoint
	}

	// A lazy detach takes the whole tree below the mount point.
	for p := range d.m.mountPoints {
		if p == full || strings.HasPrefix(p, full+"/") {
			delete(d.m.mountPoints, p)
			delete(d.m.attached, p)
		}
	}

	d.m.detached = append(d.m.detached, full)

	return nil
}

func (d *fakeDir) RemoveAllBeneath(rel string) error {
	full := filepath.Join(d.path, rel)

	d.m.mu.Lock()
	defer d.m.mu.Unlock()

	for p := range d.m.mountPoints {
		if p == full || strings.HasPrefix(p, full+"/") {
			return safemount.ErrMountPoint
		}
	}

	d.m.removed = append(d.m.removed, full)

	return nil
}

type fakeTree struct {
	m        *fakeMounter
	source   string
	readOnly bool
	idmap    string
	// attachedAt is where AttachTo put the mount.
	attachedAt string
}

func (t *fakeTree) Close() error {
	return nil
}

func (t *fakeTree) SetReadOnly() error {
	t.readOnly = true

	return nil
}

func (t *fakeTree) SetIDMap(userNamespace *os.File) error {
	t.idmap = userNamespace.Name()

	return nil
}

func (t *fakeTree) AttachTo(target dirHandle) error {
	path := target.(*fakeDir).path

	t.m.mu.Lock()
	defer t.m.mu.Unlock()

	err := t.m.failAttach[path]
	if err != nil {
		return err
	}

	if moved, ok := t.m.moveBeforeAttach[path]; ok {
		path = moved
	}

	t.attachedAt = path
	t.m.mountPoints[path] = true
	t.m.attached[path] = fakeMount{source: t.source, readOnly: t.readOnly, idmap: t.idmap}
	t.m.attaches++

	return nil
}

func (t *fakeTree) Detach() error {
	t.m.mu.Lock()
	defer t.m.mu.Unlock()

	delete(t.m.mountPoints, t.attachedAt)
	delete(t.m.attached, t.attachedAt)
	t.m.detached = append(t.m.detached, t.attachedAt)

	return nil
}

// fakeCRI records ExecSync calls.
type fakeCRI struct {
	mu      sync.Mutex
	execs   [][]string
	execIn  []string
	execErr error
}

func (r *fakeCRI) ContainerPID(context.Context, string) (int, error) {
	return testPID, nil
}

func (r *fakeCRI) ExecSync(_ context.Context, containerID string, cmd []string, _ time.Duration) (execResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.execs = append(r.execs, cmd)
	r.execIn = append(r.execIn, containerID)

	return execResult{}, r.execErr
}

// testEnv is a controller with fake Kubernetes, mounts, and CRI.
type testEnv struct {
	t        *testing.T
	ctrl     *controller
	client   *fake.Clientset
	indexer  cache.Indexer
	mounts   *fakeMounter
	cri      *fakeCRI
	recorder *events.FakeRecorder
	stateDir string
}

func newTestEnv(t *testing.T, mounts *fakeMounter, objects ...*corev1.Pod) *testEnv {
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

func (e *testEnv) newController() *controller {
	e.t.Helper()

	store, err := newRecordStore(filepath.Join(e.stateDir, recordsDir))
	require.NoError(e.t, err)

	ctrl, err := newController(controllerConfig{
		log:        logr.Discard(),
		nodeName:   testNode,
		kubeletDir: testKubeletDir,
		procRoot:   e.procRoot(),
		client:     e.client,
		pods:       corelisters.NewPodLister(e.indexer),
		mounts:     e.mounts,
		cri:        e.cri,
		recorder:   e.recorder,
		store:      store,
		busLock:    new(sync.Mutex),
	})
	require.NoError(e.t, err)

	return ctrl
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
