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
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// EndpointsPhase owns EndpointsReady: the Device Service and its endpoints.
type EndpointsPhase struct{}

// NewEndpointsPhaseParams are the dependencies of EndpointsPhase: it has none.
type NewEndpointsPhaseParams struct{}

// NewEndpointsPhase returns the constructor of EndpointsPhase.
func NewEndpointsPhase() func(NewEndpointsPhaseParams) (*EndpointsPhase, error) {
	return func(NewEndpointsPhaseParams) (*EndpointsPhase, error) {
		return &EndpointsPhase{}, nil
	}
}

// Observe reports whether the Device's endpoints accept
// connections: the Service exists and the guest runs.
func (p *EndpointsPhase) Observe(run *pass) (reconcilex.Observation, error) {
	svc, err := run.deviceService()
	if err != nil {
		return reconcilex.Observation{}, err
	}

	return endpointsObservation(run.Object(), svc), nil
}

// deviceService reads the Device Service from the cache once per pass, so
// the observe and act steps share one read. It returns nil when the Service
// does not exist.
func (s *pass) deviceService() (*corev1.Service, error) {
	if s.serviceRead {
		return s.service, nil
	}

	dev := s.Object()
	name := deviceobj.DeviceServiceName(dev.Name)

	svc, err := s.Get[corev1.Service](client.ObjectKey{Namespace: dev.Namespace, Name: name})
	if err != nil {
		return nil, fmt.Errorf("get Device Service %s: %w", name, err)
	}

	s.service, s.serviceRead = svc, true

	return svc, nil
}

func endpointsObservation(dev *devicesv1alpha1.Device, svc *corev1.Service) reconcilex.Observation {
	runtime := meta.FindStatusCondition(dev.Status.Conditions, devicesv1alpha1.DeviceConditionRuntimeReady)

	switch {
	case svc == nil:
		return reconcilex.Unhealthy(reasonServiceMissing, "Service %q does not exist", deviceobj.DeviceServiceName(dev.Name))
	case !metav1.IsControlledBy(svc, dev):
		return reconcilex.Unhealthy(reasonServiceConflict, "Service %q is controlled by another owner", svc.Name)
	case runtime == nil || runtime.Status != metav1.ConditionTrue:
		if runtime == nil {
			return reconcilex.Unhealthy(reasonPodMissing, "Waiting for Device runtime")
		}

		return reconcilex.Unhealthy(runtime.Reason, "Waiting for Device runtime: %s", runtime.Message)
	case runtime.Reason == reasonPaused:
		return reconcilex.Unhealthy(reasonPaused, "Device is paused")
	default:
		return reconcilex.Healthy(reasonReady, "Device endpoints are Ready")
	}
}

// Act keeps the ClusterIP Service in line with the planned
// endpoints and publishes them on status. The internal lifecycle port is
// never exposed.
func (p *EndpointsPhase) Act(run *pass) (reconcilex.Observation, error) {
	dev := run.Object()
	desired := deviceobj.BuildService(dev, run.plan.Endpoints)

	svc, err := run.deviceService()
	if err != nil {
		return reconcilex.Observation{}, err
	}

	switch {
	case svc == nil:
		err = run.Create(desired)
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("create Device Service %s: %w", desired.Name, err)
		}

		svc = desired
	case metav1.GetControllerOf(svc) != nil && !metav1.IsControlledBy(svc, dev):
		return endpointsObservation(dev, svc), nil
	default:
		svc, err = run.syncService(svc, desired)
		if err != nil {
			return reconcilex.Observation{}, err
		}
	}

	observed := endpointsObservation(dev, svc)

	dev.Status.ServiceName = desired.Name
	dev.Status.Endpoints = nil

	if run.pod != nil || run.oldPod != nil {
		dev.Status.Endpoints = deviceobj.BuildEndpointStatuses(dev, run.plan.Endpoints, observed.IsHealthy())
	}

	return observed, nil
}

// syncService patches the labels, owner, and spec fields the Device sets,
// only when they differ.
//
// NOTICE: unlike Pass.Apply, this syncs spec on purpose: changing a
// Service's ports or selector is safe to apply in place.
func (s *pass) syncService(svc, desired *corev1.Service) (*corev1.Service, error) {
	next := svc.DeepCopy()
	next.Labels = maps.Clone(next.Labels)

	if next.Labels == nil {
		next.Labels = make(map[string]string)
	}

	maps.Copy(next.Labels, desired.Labels)
	next.Spec.Type = desired.Spec.Type
	next.Spec.Selector = desired.Spec.Selector
	next.Spec.Ports = desired.Spec.Ports

	err := controllerutil.SetControllerReference(s.Object(), next, s.Kube().Scheme())
	if err != nil {
		return nil, fmt.Errorf("own Device Service %s: %w", svc.Name, err)
	}

	if equality.Semantic.DeepEqual(svc, next) {
		return svc, nil
	}

	err = s.Kube().Client().Patch(s, next, client.MergeFromWithOptions(svc, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return nil, fmt.Errorf("patch Device Service %s: %w", svc.Name, err)
	}

	return next, nil
}
