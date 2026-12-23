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
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

// ErrKeyNotFound indicates that a referenced ConfigMap or Secret exists but
// does not contain the requested key.
var ErrKeyNotFound = errors.New("key not found")

// ReadConfigMapKey reads ref.Key from the ConfigMap ref.Name in namespace.
// When ref.Optional is true and the ConfigMap or key is absent, it returns
// ("", false, nil).
func (k *Kube) ReadConfigMapKey(
	ctx context.Context,
	namespace string,
	ref *corev1.ConfigMapKeySelector,
) (string, bool, error) {
	if ref == nil {
		return "", false, errors.New("configMapKeyRef is nil")
	}

	optional := ref.Optional != nil && *ref.Optional

	var configMap corev1.ConfigMap

	err := k.getCached(ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      ref.Name,
	}, &configMap)
	if err != nil {
		if apierrors.IsNotFound(err) && optional {
			return "", false, nil
		}

		return "", false, err
	}

	value, found := configMap.Data[ref.Key]
	if !found {
		if optional {
			return "", false, nil
		}

		return "", false, fmt.Errorf("configmap %s/%s: %w: %s", namespace, ref.Name, ErrKeyNotFound, ref.Key)
	}

	return value, true, nil
}

// ReadSecretKey reads ref.Key from the Secret ref.Name in namespace.
// When ref.Optional is true and the Secret or key is absent, it returns
// (nil, false, nil).
func (k *Kube) ReadSecretKey(
	ctx context.Context,
	namespace string,
	ref *corev1.SecretKeySelector,
) ([]byte, bool, error) {
	if ref == nil {
		return nil, false, errors.New("secretKeyRef is nil")
	}

	optional := ref.Optional != nil && *ref.Optional

	var secret corev1.Secret

	err := k.getCached(ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      ref.Name,
	}, &secret)
	if err != nil {
		if apierrors.IsNotFound(err) && optional {
			return nil, false, nil
		}

		return nil, false, err
	}

	value, found := secret.Data[ref.Key]
	if !found {
		if optional {
			return nil, false, nil
		}

		return nil, false, fmt.Errorf("secret %s/%s: %w: %s", namespace, ref.Name, ErrKeyNotFound, ref.Key)
	}

	return value, true, nil
}

// ReadConfigMapKey reads ref.Key from a ConfigMap in the reconciled object's
// namespace.
func (s *Scope[T]) ReadConfigMapKey(ctx context.Context, ref *corev1.ConfigMapKeySelector) (string, bool, error) {
	return s.kube.ReadConfigMapKey(ctx, s.obj.GetNamespace(), ref)
}

// ReadSecretKey reads ref.Key from a Secret in the reconciled object's
// namespace.
func (s *Scope[T]) ReadSecretKey(ctx context.Context, ref *corev1.SecretKeySelector) ([]byte, bool, error) {
	return s.kube.ReadSecretKey(ctx, s.obj.GetNamespace(), ref)
}
