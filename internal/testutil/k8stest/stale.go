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

package k8stest

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// StalePods stands in for an informer cache that lags the API server for
// Pods. While frozen, Get and List of Pods through Client answer from the
// snapshot Freeze took; every other read and every write reach the server.
// It filters a List by namespace and label selector only.
type StalePods struct {
	base   client.WithWatch
	client client.WithWatch

	mu     sync.Mutex
	frozen bool
	pods   map[client.ObjectKey]*corev1.Pod
}

// NewStalePods wraps base, unfrozen.
func NewStalePods(base client.WithWatch) *StalePods {
	c := &StalePods{base: base}
	c.client = interceptor.NewClient(base, interceptor.Funcs{
		Get:  c.get,
		List: c.list,
	})

	return c
}

// Client returns the lagging client.
func (c *StalePods) Client() client.WithWatch {
	return c.client
}

// Freeze snapshots the Pods the server holds now and answers from the
// snapshot until Thaw.
func (c *StalePods) Freeze(tb testing.TB) {
	tb.Helper()

	var list corev1.PodList
	require.NoError(tb, c.base.List(context.Background(), &list))

	c.mu.Lock()
	defer c.mu.Unlock()

	c.frozen = true
	c.pods = make(map[client.ObjectKey]*corev1.Pod, len(list.Items))

	for i := range list.Items {
		c.pods[client.ObjectKeyFromObject(&list.Items[i])] = list.Items[i].DeepCopy()
	}
}

// Thaw lets the client read the server again.
func (c *StalePods) Thaw() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.frozen = false
}

func (c *StalePods) get(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	pod, isPod := obj.(*corev1.Pod)
	if !isPod || !c.frozen {
		return cl.Get(ctx, key, obj, opts...) //nolint:wrapcheck // a cache passes the server's errors through
	}

	cached, ok := c.pods[key]
	if !ok {
		return apierrors.NewNotFound(corev1.Resource("pods"), key.Name) //nolint:wrapcheck // the NotFound a cache returns
	}

	cached.DeepCopyInto(pod)

	return nil
}

func (c *StalePods) list(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	pods, isPods := list.(*corev1.PodList)
	if !isPods || !c.frozen {
		return cl.List(ctx, list, opts...) //nolint:wrapcheck // a cache passes the server's errors through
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
}
