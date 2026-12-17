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

package needy

import (
	"context"
	"errors"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nekomeowww/rc/internal/needypod"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

// daemonProvider discovers and dials the namespace's needy daemon via Kubernetes
// Deployment and Secret objects.
type daemonProvider struct {
	reader client.Reader
	dialer needy.Dialer
}

func (p *daemonProvider) Dial(ctx context.Context, namespace string) (*needy.Client, error) {
	var deployment appsv1.Deployment

	err := p.reader.Get(ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      needypod.DaemonName,
	}, &deployment)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errNeedyDaemonNotReady
		}

		return nil, fmt.Errorf("get needy daemon Deployment %s/%s: %w", namespace, needypod.DaemonName, err)
	}

	if deployment.Status.AvailableReplicas == 0 {
		return nil, errNeedyDaemonNotReady
	}

	var secret corev1.Secret

	err = p.reader.Get(ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      needypod.ClientSecretName,
	}, &secret)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errNeedyDaemonNotReady
		}

		return nil, fmt.Errorf("get needy client Secret %s/%s: %w", namespace, needypod.ClientSecretName, err)
	}

	if len(secret.Data[needypod.ClientTokenKey]) == 0 {
		return nil, errNeedyDaemonNotReady
	}

	dialer := p.dialer
	if dialer == nil {
		dialer = needy.GRPCDialer{}
	}

	raw, err := dialer.Dial(ctx, needypod.DaemonAddress(namespace), string(secret.Data[needypod.ClientTokenKey]))
	if err != nil {
		return nil, fmt.Errorf("dial needy daemon: %w", err)
	}

	return needy.NewClient(raw), nil
}

func (p *daemonProvider) IsGone(ctx context.Context, namespace string) bool {
	var deployment appsv1.Deployment

	err := p.reader.Get(ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      needypod.DaemonName,
	}, &deployment)

	return err != nil && apierrors.IsNotFound(err)
}

// translateDaemonError turns ErrUnauthenticated from any daemon RPC into a
// requeue so the controller retries after the daemon reloads its client token.
func translateDaemonError(err error) error {
	if err == nil {
		return nil
	}

	if errors.Is(err, needy.ErrUnauthenticated) {
		return reconcilex.RequeueAfter(needyDaemonPoll)
	}

	return err
}
