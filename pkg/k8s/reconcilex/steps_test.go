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

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// step and withSteps keep the deprecated Runner tests readable after the
// Step API was removed. They chain plain functions with WithReconciler.
//
// TODO: delete with the deprecated Runner (T10 of the reconcile redesign).
type step[T client.Object] func(context.Context, *reconcilex.Scope[T]) error

func stepFunc[T client.Object](_ string, fn func(context.Context, *reconcilex.Scope[T]) error) step[T] {
	return fn
}

func withSteps[T client.Object](steps ...step[T]) reconcilex.RunnerOption[T] {
	return reconcilex.WithReconciler(func(c *reconcilex.Context[T]) error {
		for _, s := range steps {
			err := s(c.Context, c.Scope)
			if err != nil {
				return err
			}
		}

		return nil
	})
}
