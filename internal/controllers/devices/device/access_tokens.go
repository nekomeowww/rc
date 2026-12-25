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

package devicectrl

import (
	"errors"
	"fmt"
	"maps"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// ensureCredentials makes the access token Secret (handed to attached
// Workspaces) and the internal token Secret (mounted by the cold Pod for the
// lifecycle service) exist, owned by the Device, with a token each.
func ensureCredentials(run *pass) (reconcilex.Observation, error) {
	dev := run.Object()

	access, err := run.ensureToken(deviceobj.DeviceTokenSecretName(dev.Name), deviceobj.DeviceTokenSecretKey)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	internal, err := run.ensureToken(deviceobj.DeviceInternalTokenSecretName(dev.Name), deviceobj.InternalTokenSecretKey)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	run.accessToken = access
	run.internalToken = internal
	dev.Status.AccessTokenSecretName = deviceobj.DeviceTokenSecretName(dev.Name)

	return reconcilex.Observation{}, nil
}

// ensureToken returns the token stored under key in the Secret name, creating
// the Secret, or adopting an unowned one and filling an empty token. It
// writes nothing when the Secret is already right.
func (s *pass) ensureToken(name, key string) (string, error) {
	dev := s.Object()

	sec, err := s.Get[corev1.Secret](client.ObjectKey{Namespace: dev.Namespace, Name: name})
	if err != nil {
		return "", fmt.Errorf("get token Secret %s: %w", name, err)
	}

	if sec == nil {
		token, err := deviceobj.GenerateRandomHex(deviceobj.TokenBytes)
		if err != nil {
			return "", fmt.Errorf("generate token for Secret %s: %w", name, err)
		}

		err = s.Create(&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
				Name:      name,
				Namespace: dev.Namespace,
				Labels: configobj.WithCacheLabel(map[string]string{
					deviceobj.LabelDeviceName: dev.Name,
				}, configobj.SecretConsumerDevices),
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				key: []byte(token),
			},
		})
		if err == nil {
			return token, nil
		}

		if !apierrors.IsAlreadyExists(err) {
			return "", err
		}

		// NOTICE: uncached read. The Secret exists but the label-filtered
		// cache does not show it, so it has no cache label yet. This read
		// happens once; the patch below labels it.
		sec, err = s.GetLive[corev1.Secret](client.ObjectKey{Namespace: dev.Namespace, Name: name})
		if err != nil {
			return "", fmt.Errorf("get live token Secret %s: %w", name, err)
		}

		if sec == nil {
			return "", errors.New("token Secret " + name + " was deleted while it was created")
		}
	}

	if owner := metav1.GetControllerOf(sec); owner != nil && !metav1.IsControlledBy(sec, dev) {
		return "", reconcilex.Fail(reasonCredentialConflict, fmt.Errorf("token Secret %s is controlled by %s %s", name, owner.Kind, owner.Name))
	}

	next := sec.DeepCopy()

	token := strings.TrimSpace(string(next.Data[key]))
	if token == "" {
		token, err = deviceobj.GenerateRandomHex(deviceobj.TokenBytes)
		if err != nil {
			return "", fmt.Errorf("generate token for Secret %s: %w", name, err)
		}

		next.Data = maps.Clone(next.Data)
		if next.Data == nil {
			next.Data = make(map[string][]byte)
		}

		next.Data[key] = []byte(token)
	}

	if next.Labels == nil {
		next.Labels = make(map[string]string)
	}

	next.Labels[deviceobj.LabelDeviceName] = dev.Name
	next.Labels = configobj.WithCacheLabel(next.Labels, configobj.SecretConsumerDevices)

	err = controllerutil.SetControllerReference(dev, next, s.Kube().Scheme())
	if err != nil {
		return "", fmt.Errorf("own token Secret %s: %w", name, err)
	}

	if equality.Semantic.DeepEqual(sec, next) {
		return token, nil
	}

	err = s.Kube().Client().Patch(s, next, client.MergeFromWithOptions(sec, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return "", fmt.Errorf("patch token Secret %s: %w", name, err)
	}

	return token, nil
}
