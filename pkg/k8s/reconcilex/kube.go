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

package reconcilex

import (
	"reflect"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func newObject[T any]() T {
	typ := reflect.TypeFor[T]()
	if typ.Kind() == reflect.Pointer {
		if obj, ok := reflect.TypeAssert[T](reflect.New(typ.Elem())); ok {
			return obj
		}
	}

	var zero T

	return zero
}

// KubeOption configures a Kube client wrapper.
type KubeOption func(*Kube)

// WithLiveReader configures the uncached reader used for live reads, usually
// mgr.GetAPIReader().
//
// Live means uncached: the read goes to the API server through the reader that
// controller-runtime calls the API reader (mgr.GetAPIReader()). Pass that
// reader with WithLiveReader; without it, live reads use the cache.
func WithLiveReader(reader client.Reader) KubeOption {
	return func(k *Kube) {
		if reader != nil {
			k.live = reader
		}
	}
}

// WithScheme configures the runtime.Scheme used when setting controller
// owner references.
func WithScheme(scheme *runtime.Scheme) KubeOption {
	return func(k *Kube) {
		if scheme != nil {
			k.scheme = scheme
		}
	}
}

// Kube is the Kubernetes access of a Reconciler: a cached controller-runtime
// Client, an uncached APIReader for reads right before an irreversible act,
// and the runtime.Scheme for owner references. Phases reach it through
// Pass.Kube and hand its plain clients to domain helpers; writes through it
// bypass the Reconciler's expectations.
type Kube struct {
	cached client.Client
	live   client.Reader
	scheme *runtime.Scheme
}

// NewKube constructs a Kube handle backed by cached. When WithLiveReader is
// omitted, live reads fall back to cached. When WithScheme is omitted, Scheme
// defaults to cached.Scheme().
func NewKube(cached client.Client, opts ...KubeOption) *Kube {
	k := &Kube{
		cached: cached,
		live:   cached,
	}
	if cached != nil {
		k.scheme = cached.Scheme()
	}

	for _, opt := range opts {
		if opt != nil {
			opt(k)
		}
	}

	return k
}

// Client returns the underlying cached controller-runtime client.
func (k *Kube) Client() client.Client {
	return k.cached
}

// LiveReader returns the uncached reader used for strong-consistency reads.
func (k *Kube) LiveReader() client.Reader {
	return k.live
}

// Scheme returns the configured runtime.Scheme.
func (k *Kube) Scheme() *runtime.Scheme {
	return k.scheme
}
