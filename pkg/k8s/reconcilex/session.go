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

import "context"

// Session carries a request context and its Kube client into stateless
// package-level model functions. *Context[T] satisfies Session directly.
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Pass in phases, and pure functions in domain packages.
type Session interface {
	context.Context
	Kube() *Kube
}

type session struct {
	context.Context

	kube *Kube
}

// NewSession pairs ctx with kube for callers outside a *Context[T] callback
// (such as finalizers, watch mappers, or standalone helpers).
//
// TODO: delete when the last controller has moved to New (T10 of the reconcile redesign).
//
// Deprecated: removed by T3–T8 of the reconcile redesign. Use Pass in phases, and pure functions in domain packages.
func NewSession(ctx context.Context, kube *Kube) Session {
	return &session{
		Context: ctx,
		kube:    kube,
	}
}

func (s *session) Kube() *Kube {
	return s.kube
}
