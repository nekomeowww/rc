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

// Package dataplanesecrets provides stateless Kubernetes data access and pure
// validation for Workspace Data Plane access token Secrets.
package dataplanesecrets

import (
	"fmt"
	"time"

	"github.com/nekomeowww/xo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	// DefaultTokenKey is the default Secret data key storing a Workspace's
	// Data Plane bearer token.
	DefaultTokenKey = "token"

	// MinTokenSize is the minimum accepted byte length for a Data Plane token.
	MinTokenSize = 32
)

// Name returns the deterministic Secret name generated for a Workspace when no
// external accessTokenSecretRef is configured.
func Name(workspaceName string) string {
	return workspaceName + "-data-plane-token"
}

// FindOne reads a Secret from the informer cache. It returns (nil, nil) when
// the Secret does not exist.
func FindOne(s reconcilex.Session, namespace, name string) (*corev1.Secret, error) {
	secret, err := s.Kube().GetCachedOne[*corev1.Secret](s, client.ObjectKey{
		Namespace: namespace,
		Name:      name,
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	return secret, nil
}

// ValidateExternal checks an already-fetched user-supplied access token Secret
// and returns a retryable *reconcilex.ConditionError when the Secret, key, or
// minimum token length requirement is not satisfied.
func ValidateExternal(secret *corev1.Secret, name, key string, retryAfter time.Duration) error {
	if secret == nil {
		return reconcilex.RetryableRejection(
			workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound,
			fmt.Sprintf("Data Plane access token Secret %s not found", name),
			retryAfter,
		)
	}

	if key == "" {
		key = DefaultTokenKey
	}

	token, exists := secret.Data[key]
	if !exists {
		return reconcilex.RetryableRejection(
			workspacesv1alpha1.WorkspaceReasonAccessTokenNotFound,
			fmt.Sprintf("Data Plane access token Secret %s is missing key %q", name, key),
			retryAfter,
		)
	}

	if len(token) < MinTokenSize {
		return reconcilex.RetryableRejection(
			workspacesv1alpha1.WorkspaceReasonInvalidAccessToken,
			fmt.Sprintf("Data Plane access token in Secret %s/%s must be at least %d bytes", name, key, MinTokenSize),
			retryAfter,
		)
	}

	return nil
}

// UpsertGenerated ensures ws's auto-generated access token Secret exists with a
// token of at least MinTokenSize bytes. On a converged steady-state pass it
// performs a single cached GET and zero writes.
func UpsertGenerated(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) (string, error) {
	secretName := Name(ws.Name)

	existing, err := FindOne(session, ws.Namespace, secretName)
	if err != nil {
		return "", fmt.Errorf("get Data Plane token Secret %s: %w", secretName, err)
	}

	if existing != nil && len(existing.Data[DefaultTokenKey]) >= MinTokenSize {
		return secretName, nil
	}

	rawToken := xo.RandomHashString(MinTokenSize)
	data := map[string][]byte{
		DefaultTokenKey: []byte(rawToken),
	}

	if existing == nil {
		secret := &corev1.Secret{
			Name:      secretName,
			Namespace: ws.Namespace,
			Type:      corev1.SecretTypeOpaque,
			Data:      data,
		}

		err = controllerutil.SetControllerReference(ws, secret, session.Kube().Scheme())
		if err != nil {
			return "", fmt.Errorf("set controller reference on Data Plane token Secret: %w", err)
		}

		err = session.Kube().Client().Create(session, secret)
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return "", fmt.Errorf("create Data Plane token Secret %s: %w", secretName, err)
		}

		return secretName, nil
	}

	existing.Data = data

	err = controllerutil.SetControllerReference(ws, existing, session.Kube().Scheme())
	if err != nil {
		return "", fmt.Errorf("set controller reference on Data Plane token Secret: %w", err)
	}

	err = session.Kube().Client().Update(session, existing)
	if err != nil {
		return "", fmt.Errorf("update Data Plane token Secret %s: %w", secretName, err)
	}

	return secretName, nil
}
