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

// Package reconcilextest builds reconcilex passes for tests of phase
// handlers, so a test calls a handler's Observe, Act, and Blocked steps
// directly instead of running a whole Reconciler pass.
package reconcilextest

import (
	"testing"

	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// NewPass returns a Pass over obj backed by a fake client that holds obj and
// objs, with the client-go scheme and a status subresource for obj. The fake
// client is both the cache and the live reader. The Pass lives until the test
// ends; it writes no status at its end.
//
// Use NewPassFromClient for kinds that the client-go scheme does not hold,
// such as custom resources, or for a client with indexes or interceptors.
func NewPass[T client.Object](tb testing.TB, obj T, objs ...client.Object) *reconcilex.Pass[T] {
	tb.Helper()

	c := fake.NewClientBuilder().
		WithScheme(scheme.Scheme).
		WithObjects(append([]client.Object{obj}, objs...)...).
		WithStatusSubresource(obj).
		Build()

	return NewPassFromClient(tb, c, obj)
}

// NewPassFromClient returns a Pass over obj that reads and writes through c,
// which is both the cache and the live reader, with the scheme of c. opts are
// the reconcilex options NewPass reads, such as reconcilex.WithClock. A test
// that reads obj back from c must add obj to c itself.
func NewPassFromClient[T client.Object](tb testing.TB, c client.Client, obj T, opts ...reconcilex.Option) *reconcilex.Pass[T] {
	tb.Helper()

	kube := reconcilex.NewKube(c, reconcilex.WithLiveReader(c), reconcilex.WithScheme(c.Scheme()))

	pass, err := reconcilex.NewPass(tb.Context(), kube, obj, opts...)
	if err != nil {
		tb.Fatalf("new reconcilex pass: %v", err)
	}

	return pass
}
