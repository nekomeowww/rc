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

package reconcilex_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	clocktesting "k8s.io/utils/clock/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	labelReplicaOf = "example.com/replica-of"
	labelState     = "example.com/state"
	stateIdle      = "idle"
	stateClaimed   = "claimed"
	spareName      = "spare"
	replicaName    = "replica"
)

// staleCache freezes what the cache returns for Pods: while frozen, Get
// and List of Pods answer from the snapshot taken at freeze time, the way an
// informer that has not seen the latest writes does. Writes still reach the
// fake API server.
type staleCache struct {
	mu     sync.Mutex
	frozen bool
	// getsCaughtUp lets Get read the API server while List stays frozen:
	// the informer caught up between a List and a Get of the same pass.
	getsCaughtUp bool
	pods         map[client.ObjectKey]*corev1.Pod
}

func (c *staleCache) freeze(t *testing.T, reader client.Client) {
	t.Helper()

	var list corev1.PodList
	require.NoError(t, reader.List(context.Background(), &list))

	c.mu.Lock()
	defer c.mu.Unlock()

	c.frozen = true
	c.pods = map[client.ObjectKey]*corev1.Pod{}

	for i := range list.Items {
		c.pods[client.ObjectKeyFromObject(&list.Items[i])] = list.Items[i].DeepCopy()
	}
}

func (c *staleCache) thaw() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.frozen = false
}

// catchUpGets lets Get read the API server while List stays frozen.
func (c *staleCache) catchUpGets() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.getsCaughtUp = true
}

// show puts pod into the frozen snapshot, the way an informer that saw its
// create but no later write does.
func (c *staleCache) show(pod *corev1.Pod) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.pods[client.ObjectKeyFromObject(pod)] = pod.DeepCopy()
}

func (c *staleCache) funcs() interceptor.Funcs {
	return interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			c.mu.Lock()
			defer c.mu.Unlock()

			pod, isPod := obj.(*corev1.Pod)
			if !isPod || !c.frozen || c.getsCaughtUp {
				return cl.Get(ctx, key, obj, opts...)
			}

			cached, ok := c.pods[key]
			if !ok {
				return apierrors.NewNotFound(corev1.Resource("pods"), key.Name)
			}

			cached.DeepCopyInto(pod)

			return nil
		},
		List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			c.mu.Lock()
			defer c.mu.Unlock()

			pods, isPods := list.(*corev1.PodList)
			if !isPods || !c.frozen {
				return cl.List(ctx, list, opts...)
			}

			var listOpts client.ListOptions
			listOpts.ApplyOptions(opts)

			pods.Items = nil

			for _, pod := range c.pods {
				if listOpts.Namespace != "" && pod.Namespace != listOpts.Namespace {
					continue
				}

				if listOpts.LabelSelector != nil && !listOpts.LabelSelector.Matches(labels.Set(pod.Labels)) {
					continue
				}

				pods.Items = append(pods.Items, *pod.DeepCopy())
			}

			return nil
		},
	}
}

// replicaPhase keeps want idle replica Pods of the Widget, counted from a
// cached List.
func replicaPhase(want int, created *int) *reconcilex.Phase[*widgetPass] {
	return &reconcilex.Phase[*widgetPass]{
		Name: "Replicas",
		Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
			w := s.Object()

			pods, err := s.List[corev1.PodList](
				client.InNamespace(w.Namespace),
				client.MatchingLabels{labelReplicaOf: w.Name, labelState: stateIdle},
			)
			if err != nil {
				return reconcilex.Observation{}, err
			}

			for n := len(pods.Items); n < want; n++ {
				*created++

				err = s.Create(&corev1.Pod{
					Namespace: w.Namespace,
					Name:      fmt.Sprintf("%s-replica-%d", w.Name, *created),
					Labels:    map[string]string{labelReplicaOf: w.Name, labelState: stateIdle},
					Spec:      corev1.PodSpec{Containers: []corev1.Container{{Name: replicaName, Image: w.Spec.Image}}},
				})
				if err != nil {
					return reconcilex.Observation{}, err
				}
			}

			return reconcilex.Observation{}, nil
		}),
	}
}

func TestPassList(t *testing.T) {
	t.Parallel()

	t.Run("counts its own creates while the cache lags them", func(t *testing.T) {
		t.Parallel()

		cache := new(staleCache)
		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = cache.funcs()

		created := 0
		ctl := newWidgetController(widgetPhases(replicaPhase(2, &created)))
		r := h.reconciler(ctl)

		cache.freeze(t, h.client)

		for range 3 {
			_, err := reconcileWidget(t, r)
			require.NoError(t, err)
		}

		// The Widget Pod plus two replicas, never a third.
		assert.Equal(t, 3, h.calls.get("create"))
	})

	// ROOT CAUSE:
	//
	// List read a pending create through the expectation overlay alone, so
	// a replica someone else deleted before the cache saw it kept counting
	// until the expectation expired, and the pool stayed short.
	//
	// A later pass now confirms such a create with one uncached read.
	t.Run("forgets a listed replica that was deleted before the cache showed it", func(t *testing.T) {
		t.Parallel()

		cache := new(staleCache)
		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = cache.funcs()

		created := 0
		ctl := newWidgetController(widgetPhases(replicaPhase(1, &created)))
		r := h.reconciler(ctl)

		cache.freeze(t, h.client)

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		require.Equal(t, 1, created)

		require.NoError(t, h.client.Delete(context.Background(), &corev1.Pod{Namespace: testNamespace, Name: "w-replica-1"}))

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, 2, created, "the deleted replica no longer counts")
	})

	// ROOT CAUSE:
	//
	// When the cached List missed a created replica and the cache caught up
	// before List read the replica by key, the overlay returned the cached
	// copy and dropped the expectation. List treated "same as cached" as
	// "already in the list" and did not add it, so the caller counted one
	// replica short and created another.
	//
	// List now adds an expected child that the list lacks whenever the
	// child it believes in matches the selector.
	t.Run("counts a replica the cache shows only after the List", func(t *testing.T) {
		t.Parallel()

		cache := new(staleCache)
		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = cache.funcs()

		created := 0
		ctl := newWidgetController(widgetPhases(replicaPhase(2, &created)))
		r := h.reconciler(ctl)

		cache.freeze(t, h.client)

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		require.Equal(t, 2, created)

		// The informer catches up between the List and the Get of one pass.
		cache.catchUpGets()

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, 2, created, "the replicas the List missed still count")
	})

	// ROOT CAUSE:
	//
	// List read every pending expectation of the listed kind, across all
	// parents, and filtered by namespace and labels only after confirming
	// each unseen create with an uncached GET. A pass over one Widget made
	// uncached reads for the replicas other Widgets created, and an error of
	// such a read failed it.
	//
	// List now skips an expectation whose key is outside the listed
	// namespace or whose written child does not match the label selector.
	t.Run("reads no other parent's pending creates", func(t *testing.T) {
		t.Parallel()

		other := newWidget("a", "busybox")
		other.Namespace = "other"
		cache := new(staleCache)
		h := newHarness(t, other, newWidget("c", "busybox"), newWidget("w", "busybox"))
		h.faults = cache.funcs()

		created := 0
		ctl := newWidgetController(widgetPhases(replicaPhase(2, &created)))
		r := h.reconciler(ctl)

		cache.freeze(t, h.client)

		_, err := r.Reconcile(context.Background(), ctrl.Request{Namespace: "other", Name: "a"})
		require.NoError(t, err)
		_, err = r.Reconcile(context.Background(), reconcileRequest("c"))
		require.NoError(t, err)

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Zero(t, h.calls.get("live-get"), "the pass over w reads no replica of a or c")
	})

	t.Run("creates a replacement once the cache shows a replica that left the selector", func(t *testing.T) {
		t.Parallel()

		cache := new(staleCache)
		h := newHarness(t, newWidget("w", "busybox"))
		h.faults = cache.funcs()

		created := 0
		ctl := newWidgetController(widgetPhases(replicaPhase(1, &created)))
		r := h.reconciler(ctl)

		cache.freeze(t, h.client)

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		require.Equal(t, 1, created)

		// Another controller claims the replica, and the cache catches up.
		cache.thaw()

		var replica corev1.Pod
		require.NoError(t, h.client.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "w-replica-1"}, &replica))

		replica.Labels[labelState] = stateClaimed
		require.NoError(t, h.client.Update(context.Background(), &replica))

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, 2, created, "the claimed replica no longer counts")
	})

	t.Run("lists its own deletes as terminating", func(t *testing.T) {
		t.Parallel()

		replica := &corev1.Pod{
			Namespace: testNamespace,
			Name:      "w-replica-0",
			UID:       "replica-uid",
			Labels:    map[string]string{labelReplicaOf: "w", labelState: stateIdle},
		}
		cache := new(staleCache)
		h := newHarness(t, newWidget("w", "busybox"), replica)
		h.faults = cache.funcs()

		var terminating []bool

		scaleDown := &reconcilex.Phase[*widgetPass]{
			Name: "ScaleDown",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				pods, err := s.List[corev1.PodList](client.MatchingLabels{labelReplicaOf: "w"})
				if err != nil {
					return reconcilex.Observation{}, err
				}

				for i := range pods.Items {
					pod := &pods.Items[i]
					terminating = append(terminating, pod.DeletionTimestamp != nil)

					err = s.Delete(pod)
					if err != nil {
						return reconcilex.Observation{}, err
					}
				}

				return reconcilex.Observation{}, nil
			}),
		}
		ctl := newWidgetController(widgetPhases(scaleDown))
		r := h.reconciler(ctl)

		cache.freeze(t, h.client)

		for range 2 {
			_, err := reconcileWidget(t, r)
			require.NoError(t, err)
		}

		assert.Equal(t, []bool{false, true}, terminating)
		assert.Equal(t, 1, h.calls.get("delete"))
	})
}

func TestPassAdopt(t *testing.T) {
	t.Parallel()

	spare := func() *corev1.Pod {
		return &corev1.Pod{
			Namespace: testNamespace,
			Name:      spareName,
			UID:       "spare-uid",
			Labels:    map[string]string{labelState: stateIdle},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "example.com/v1",
				Kind:       "Pool",
				Name:       "pool",
				UID:        "pool-uid",
				Controller: new(true),
			}},
		}
	}

	// claimPhase claims one idle Pod unless the Widget already controls one,
	// found by label from the cache.
	claimPhase := func(claims *int) *reconcilex.Phase[*widgetPass] {
		return &reconcilex.Phase[*widgetPass]{
			Name: "Claim",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				w := s.Object()

				mine, err := s.List[corev1.PodList](client.MatchingLabels{labelReplicaOf: w.Name, labelState: stateClaimed})
				if err != nil {
					return reconcilex.Observation{}, err
				}

				for i := range mine.Items {
					if metav1.IsControlledBy(&mine.Items[i], w) {
						return reconcilex.Observation{}, nil
					}
				}

				idle, err := s.List[corev1.PodList](client.MatchingLabels{labelState: stateIdle})
				if err != nil {
					return reconcilex.Observation{}, err
				}

				for i := range idle.Items {
					err = s.Adopt(&idle.Items[i], func(pod *corev1.Pod) {
						pod.Labels[labelState] = stateClaimed
						pod.Labels[labelReplicaOf] = w.Name
					})
					if apierrors.IsConflict(err) {
						continue
					}

					if err != nil {
						return reconcilex.Observation{}, err
					}

					*claims++

					return reconcilex.Observation{}, nil
				}

				return reconcilex.Observation{}, nil
			}),
		}
	}

	t.Run("does not claim a second child while the cache lags the claim", func(t *testing.T) {
		t.Parallel()

		second := spare()
		second.Name = "spare-2"
		second.UID = "spare-2-uid"

		cache := new(staleCache)
		h := newHarness(t, newWidget("w", "busybox"), spare(), second)
		h.faults = cache.funcs()

		claims := 0
		ctl := newWidgetController(widgetPhases(claimPhase(&claims)))
		r := h.reconciler(ctl)

		cache.freeze(t, h.client)

		for range 3 {
			_, err := reconcileWidget(t, r)
			require.NoError(t, err)
		}

		assert.Equal(t, 1, claims)

		cache.thaw()

		var claimed corev1.PodList
		require.NoError(t, h.client.List(context.Background(), &claimed, client.MatchingLabels{labelState: stateClaimed}))
		require.Len(t, claimed.Items, 1)
		assert.True(t, metav1.IsControlledBy(&claimed.Items[0], h.widget()))
	})

	t.Run("reads the adopted child by name while the cache lags", func(t *testing.T) {
		t.Parallel()

		cache := new(staleCache)
		h := newHarness(t, newWidget("w", "busybox"), spare())
		h.faults = cache.funcs()

		var controlled []bool

		claimByName := &reconcilex.Phase[*widgetPass]{
			Name: "ClaimByName",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				pod, err := s.Get[corev1.Pod](client.ObjectKey{Namespace: testNamespace, Name: spareName})
				if err != nil || pod == nil {
					return reconcilex.Observation{}, err
				}

				controlled = append(controlled, metav1.IsControlledBy(pod, s.Object()))
				if metav1.IsControlledBy(pod, s.Object()) {
					return reconcilex.Observation{}, nil
				}

				return reconcilex.Observation{}, s.Adopt(pod, nil)
			}),
		}
		ctl := newWidgetController(widgetPhases(claimByName))
		r := h.reconciler(ctl)

		cache.freeze(t, h.client)

		for range 2 {
			_, err := reconcileWidget(t, r)
			require.NoError(t, err)
		}

		assert.Equal(t, []bool{false, true}, controlled)
	})

	t.Run("loses a race to a competing claim with a conflict", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"), newWidget("rival", "busybox"), spare())

		claims := 0
		ctl := newWidgetController(widgetPhases(claimPhase(&claims)))
		r := h.reconciler(ctl)

		var stale corev1.Pod
		require.NoError(t, h.client.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: spareName}, &stale))

		// The rival claims first.
		_, err := r.Reconcile(context.Background(), reconcileRequest("rival"))
		require.NoError(t, err)
		require.Equal(t, 1, claims)

		// A claim from the copy read before the rival's write conflicts.
		rejected := &adoptOnce{pod: stale.DeepCopy()}
		staleClaimer := h.reconciler(newWidgetController(widgetPhases(&reconcilex.Phase[*widgetPass]{Name: "StaleClaim", Handler: reconcilex.ActFunc[*widgetPass](rejected.act)})))
		_, err = staleClaimer.Reconcile(context.Background(), reconcileRequest("w"))
		require.NoError(t, err)
		assert.True(t, apierrors.IsConflict(rejected.err), "got %v", rejected.err)

		var pod corev1.Pod
		require.NoError(t, h.client.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: spareName}, &pod))
		assert.Equal(t, "rival", metav1.GetControllerOf(&pod).Name)
	})

	t.Run("refuses a child without a resourceVersion", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t, newWidget("w", "busybox"))
		attempt := &adoptOnce{pod: spare()}
		ctl := newWidgetController(widgetPhases(&reconcilex.Phase[*widgetPass]{Name: "Claim", Handler: reconcilex.ActFunc[*widgetPass](attempt.act)}))

		_, err := reconcileWidget(t, h.reconciler(ctl))
		require.ErrorContains(t, err, "no resourceVersion")
		assert.Equal(t, 0, h.calls.get("update"))
	})
}

// adoptOnce adopts pod in the first pass and keeps the error.
type adoptOnce struct {
	pod  *corev1.Pod
	done bool
	err  error
}

func (a *adoptOnce) act(s *widgetPass) (reconcilex.Observation, error) {
	if a.done {
		return reconcilex.Observation{}, nil
	}

	a.done = true
	a.err = s.Adopt(a.pod, nil)

	if apierrors.IsConflict(a.err) {
		return reconcilex.Observation{}, nil
	}

	return reconcilex.Observation{}, a.err
}

func TestPassDeleteUnchanged(t *testing.T) {
	t.Parallel()

	replica := func() *corev1.Pod {
		return &corev1.Pod{
			Namespace: testNamespace,
			Name:      replicaName,
			UID:       "replica-uid",
			Labels:    map[string]string{labelState: stateIdle},
		}
	}

	deletePhase := func(results *[]bool) *reconcilex.Phase[*widgetPass] {
		return &reconcilex.Phase[*widgetPass]{
			Name: "Recycle",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				pod, err := s.Get[corev1.Pod](client.ObjectKey{Namespace: testNamespace, Name: replicaName})
				if err != nil {
					return reconcilex.Observation{}, err
				}

				if pod == nil {
					pod = replica()
				}

				gone, err := s.DeleteUnchanged(pod)
				*results = append(*results, gone)

				return reconcilex.Observation{}, err
			}),
		}
	}

	t.Run("does not delete a child that changed since the pass read it", func(t *testing.T) {
		t.Parallel()

		cache := new(staleCache)
		h := newHarness(t, newWidget("w", "busybox"), replica())
		h.faults = cache.funcs()

		var results []bool

		ctl := newWidgetController(widgetPhases(deletePhase(&results)))
		r := h.reconciler(ctl)

		// The cache keeps the copy from before a claim relabels the replica.
		cache.freeze(t, h.client)

		var pod corev1.Pod
		require.NoError(t, h.client.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: replicaName}, &pod))
		pod.Labels[labelState] = stateClaimed
		require.NoError(t, h.client.Update(context.Background(), &pod))

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, []bool{false}, results)

		var after corev1.Pod
		require.NoError(t, h.client.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: replicaName}, &after))
		assert.Nil(t, after.DeletionTimestamp)
	})

	t.Run("deletes an unchanged child once and reports a missing one as gone", func(t *testing.T) {
		t.Parallel()

		cache := new(staleCache)
		h := newHarness(t, newWidget("w", "busybox"), replica())
		h.faults = cache.funcs()

		var results []bool

		ctl := newWidgetController(widgetPhases(deletePhase(&results)))
		r := h.reconciler(ctl)

		cache.freeze(t, h.client)

		for range 2 {
			_, err := reconcileWidget(t, r)
			require.NoError(t, err)
		}

		assert.Equal(t, 1, h.calls.get("delete"), "the second pass sees its own delete")

		cache.thaw()

		_, err := reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, []bool{true, true, true}, results)
	})
}

// gatedReader is an uncached reader whose first Get of key waits for open
// before it reads, so a test can run another pass while that read is in
// flight.
type gatedReader struct {
	client.Reader

	key     client.ObjectKey
	entered chan struct{}
	open    chan struct{}
	gated   atomic.Bool
}

func (g *gatedReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if key == g.key && g.gated.CompareAndSwap(false, true) {
		close(g.entered)
		<-g.open
	}

	return g.Reader.Get(ctx, key, obj, opts...)
}

func TestPassExpectationRaces(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// A pass that confirmed another pass's unseen create checked the
	// expectation, read the child from the API server, and then dropped
	// whatever expectation the key held when the read returned NotFound.
	// When the parent's own pass deleted the child during that read, the
	// confirmation dropped the newer delete expectation, and a stale cached
	// copy made the parent delete the child a second time.
	//
	// A confirmation now settles only the expectation it read for.
	t.Run("does not drop a delete recorded while another pass confirms the create", func(t *testing.T) {
		t.Parallel()

		childKey := client.ObjectKey{Namespace: testNamespace, Name: "x"}
		cache := new(staleCache)
		h := newHarness(t, newWidget("w", "busybox"), newWidget("b", "busybox"))
		h.faults = cache.funcs()

		created := false
		childPhase := &reconcilex.Phase[*widgetPass]{
			Name: "Child",
			Handler: reconcilex.ActFunc[*widgetPass](func(s *widgetPass) (reconcilex.Observation, error) {
				if s.Object().Name == "b" {
					// b lists every Pod of the namespace, x included.
					_, err := s.List[corev1.PodList](client.InNamespace(testNamespace))
					return reconcilex.Observation{}, err
				}

				child, err := s.Get[corev1.Pod](childKey)
				if err != nil {
					return reconcilex.Observation{}, err
				}

				switch {
				case child == nil && !created:
					created = true

					return reconcilex.Observation{}, s.Create(&corev1.Pod{
						Namespace: testNamespace,
						Name:      childKey.Name,
						// The fake API server assigns no UID, and Delete
						// expects only a child with one.
						UID:  "x-uid",
						Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: replicaName, Image: "busybox"}}},
					})
				case child != nil && child.DeletionTimestamp == nil:
					return reconcilex.Observation{}, s.Delete(child)
				}

				return reconcilex.Observation{}, nil
			}),
		}
		ctl := newWidgetController(widgetPhases(childPhase))

		live := &gatedReader{Reader: h.live, key: childKey, entered: make(chan struct{}), open: make(chan struct{})}
		kube := reconcilex.NewKube(h.client, reconcilex.WithLiveReader(live), reconcilex.WithScheme(h.scheme))
		r, err := reconcilex.New("widget", kube, ctl, reconcilex.WithClock(h.clock))
		require.NoError(t, err)

		cache.freeze(t, h.client)

		// w creates x; the cache does not show it.
		_, err = reconcileWidget(t, r)
		require.NoError(t, err)

		var createdChild corev1.Pod
		require.NoError(t, h.live.Get(context.Background(), childKey, &createdChild))

		// b starts to confirm the create of x, and w deletes x meanwhile.
		bDone := make(chan error, 1)

		go func() {
			_, err := r.Reconcile(context.Background(), reconcileRequest("b"))
			bDone <- err
		}()

		<-live.entered

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		require.Equal(t, 1, h.calls.get("delete"))

		close(live.open)
		require.NoError(t, <-bDone)

		// The cache now shows the create of x, but not yet its delete.
		cache.show(&createdChild)

		_, err = reconcileWidget(t, r)
		require.NoError(t, err)
		assert.Equal(t, 1, h.calls.get("delete"), "x is deleted once")
	})
}

func TestNewPass(t *testing.T) {
	t.Parallel()

	t.Run("builds a pass that phase steps run on directly", func(t *testing.T) {
		t.Parallel()

		widget := newWidget("w", "busybox")
		widget.Generation = 4
		cluster := exampleCluster([]client.Object{newWidget("w", "busybox")})
		start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

		pass, err := reconcilex.NewPass(t.Context(), reconcilex.NewKube(cluster, reconcilex.WithScheme(cluster.Scheme())), widget,
			reconcilex.WithClock(clocktesting.NewFakePassiveClock(start)))
		require.NoError(t, err)

		assert.Same(t, widget, pass.Object())
		assert.Equal(t, int64(4), pass.Generation())
		assert.Equal(t, start, pass.Now())

		state, err := newWidgetPass(pass)
		require.NoError(t, err)

		observed, err := podHandler{}.Act(state)
		require.NoError(t, err)
		assert.Equal(t, reasonPodPending, observed.Reason())
		assert.Equal(t, "w", widget.Status.PodName, "Act changes status in memory")

		pod, err := pass.Get[corev1.Pod](pass.Key())
		require.NoError(t, err)
		require.NotNil(t, pod, "the pass reads the Pod it created")
	})

	t.Run("rejects a Kube without a client", func(t *testing.T) {
		t.Parallel()

		_, err := reconcilex.NewPass(t.Context(), nil, newWidget("w", "busybox"))
		require.ErrorContains(t, err, "Kube has no client")
	})
}
