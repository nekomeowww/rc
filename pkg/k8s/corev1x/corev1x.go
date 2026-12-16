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

// Package corev1x provides thin, side-effect-free builders and accessors for
// Kubernetes corev1 primitives without coupling to project-specific CRDs.
package corev1x

import (
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
)

// CloneResourceRequirements returns a deep copy of req.
func CloneResourceRequirements(req corev1.ResourceRequirements) corev1.ResourceRequirements {
	return *req.DeepCopy()
}

// AttachClaims appends any DRA ResourceClaim references not already present on
// container.Resources.Claims, preserving existing order.
func AttachClaims(container *corev1.Container, claims []corev1.ResourceClaim) {
	if container == nil || len(claims) == 0 {
		return
	}

	for _, claim := range claims {
		if slices.ContainsFunc(container.Resources.Claims, func(existing corev1.ResourceClaim) bool {
			return existing.Name == claim.Name && existing.Request == claim.Request
		}) {
			continue
		}

		container.Resources.Claims = append(container.Resources.Claims, claim)
	}
}

// EnsureEnvVar sets or replaces an environment variable by Name and returns the
// updated slice without mutating the caller's backing array.
func EnsureEnvVar(envs []corev1.EnvVar, env corev1.EnvVar) []corev1.EnvVar {
	out := slices.Clone(envs)
	for i := range out {
		if out[i].Name == env.Name {
			out[i] = env

			return out
		}
	}

	return append(out, env)
}

// SetPrivileged returns a copy of sc (initializing one if nil) with Privileged
// set to privileged.
func SetPrivileged(sc *corev1.SecurityContext, privileged bool) *corev1.SecurityContext {
	var out *corev1.SecurityContext
	if sc == nil {
		out = &corev1.SecurityContext{}
	} else {
		out = sc.DeepCopy()
	}

	out.Privileged = ptr.To(privileged)

	return out
}
