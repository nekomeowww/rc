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
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// BenchmarkReconcileHooks runs one steady-state pass of the widget
// controller: every phase runs and the pass writes nothing. Compare
// allocs/op of the two cases with the pass before hooks existed.
func BenchmarkReconcileHooks(b *testing.B) {
	bench := func(b *testing.B, opts ...reconcilex.Option) {
		b.Helper()

		scheme := widgetScheme(b)
		cluster := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(&Widget{}).
			WithObjects(newWidget("w", "busybox"), runningPod("busybox")).
			Build()

		r, err := reconcilex.New("widget", reconcilex.NewKube(cluster, reconcilex.WithScheme(scheme)), newWidgetController(widgetPhases()), opts...)
		if err != nil {
			b.Fatal(err)
		}

		ctx := context.Background()
		req := reconcileRequest("w")

		// The first pass writes status; the rest are the steady state.
		_, err = r.Reconcile(ctx, req)
		if err != nil {
			b.Fatal(err)
		}

		b.ReportAllocs()

		for b.Loop() {
			_, err = r.Reconcile(ctx, req)
			if err != nil {
				b.Fatal(err)
			}
		}
	}

	b.Run("without hooks", func(b *testing.B) {
		bench(b)
	})

	b.Run("with two hooks", func(b *testing.B) {
		hook := &reconcilex.Hook{
			PassStart:  func(ctx context.Context, _ reconcilex.PassInfo) context.Context { return ctx },
			PassEnd:    func(context.Context, reconcilex.PassInfo, reconcilex.PassResult) {},
			PhaseStart: func(ctx context.Context, _ reconcilex.PhaseInfo) context.Context { return ctx },
			PhaseEnd:   func(context.Context, reconcilex.PhaseInfo, reconcilex.PhaseResult) {},
		}

		bench(b, reconcilex.WithHooks(hook, hook))
	})
}
