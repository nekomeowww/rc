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

package gateway

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	rcapierrors "github.com/nekomeowww/rc/pkg/apierrors"
	"github.com/nekomeowww/rc/pkg/deviceproto"
	"github.com/nekomeowww/rc/pkg/echox"
)

// DeviceTarget describes the resolved control and stream endpoints for a Device Pod.
type DeviceTarget struct {
	Namespace      string
	Name           string
	Ready          bool
	ControlAddress string
	StreamAddress  string
	AccessToken    string
}

// DeviceResolver looks up the live control/stream addresses and access token for a Device.
type DeviceResolver interface {
	ResolveDevice(ctx context.Context, namespace, name string) (DeviceTarget, error)
}

// KubernetesDeviceResolver resolves Device endpoints from Kubernetes Device and Secret objects.
type KubernetesDeviceResolver struct {
	client client.Reader
}

var _ DeviceResolver = (*KubernetesDeviceResolver)(nil)

// NewKubernetesDeviceResolver creates a DeviceResolver backed by a Kubernetes client.Reader.
func NewKubernetesDeviceResolver(reader client.Reader) *KubernetesDeviceResolver {
	return &KubernetesDeviceResolver{
		client: reader,
	}
}

// ResolveDevice looks up the Device CR and its access token Secret.
func (r *KubernetesDeviceResolver) ResolveDevice(ctx context.Context, namespace, name string) (DeviceTarget, error) {
	var dev devicesv1alpha1.Device

	err := r.client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &dev)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return DeviceTarget{}, ErrNotFound
		}

		return DeviceTarget{}, fmt.Errorf("get device %s/%s: %w", namespace, name, err)
	}

	var token string

	if dev.Status.AccessTokenSecretName != "" {
		var sec corev1.Secret

		err := r.client.Get(ctx, types.NamespacedName{
			Namespace: namespace,
			Name:      dev.Status.AccessTokenSecretName,
		}, &sec)
		if err != nil {
			return DeviceTarget{}, fmt.Errorf("get device token secret %s/%s: %w", namespace, dev.Status.AccessTokenSecretName, err)
		}

		token = strings.TrimSpace(string(sec.Data[deviceproto.AccessTokenSecretKey]))
	}

	controlPort := dev.Status.ControlPort
	if controlPort <= 0 {
		controlPort = deviceproto.DefaultControlPort
	}

	streamPort := dev.Status.StreamPort
	if streamPort <= 0 {
		streamPort = deviceproto.DefaultStreamPort
	}

	podIP := strings.TrimSpace(dev.Status.RuntimePodIP)

	target := DeviceTarget{
		Namespace:   namespace,
		Name:        name,
		Ready:       dev.Status.Phase == devicesv1alpha1.DevicePhaseRunning && podIP != "",
		AccessToken: token,
	}
	if podIP != "" {
		target.ControlAddress = net.JoinHostPort(podIP, strconv.Itoa(int(controlPort)))
		target.StreamAddress = net.JoinHostPort(podIP, strconv.Itoa(int(streamPort)))
	}

	return target, nil
}

// WithDeviceResolver enables /namespaces/:namespace/devices/:name/{control,stream} proxying on the gateway.
func WithDeviceResolver(dr DeviceResolver) ServerOption {
	return func(s *Server) {
		s.deviceResolver = dr
	}
}

func (s *Server) deviceProxyHandler(channel string) echo.HandlerFunc {
	return echox.Wrap(func(c *echo.Context) (echox.Response, error) {
		if s.deviceResolver == nil {
			return nil, rcapierrors.NotFound("device data plane is not enabled on this gateway")
		}

		namespace := c.Param("namespace")
		name := c.Param("name")

		target, err := s.deviceResolver.ResolveDevice(c.Request().Context(), namespace, name)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, rcapierrors.NotFound(fmt.Sprintf("device %s/%s not found", namespace, name))
			}

			return nil, rcapierrors.Internal(fmt.Sprintf("resolve device %s/%s: %v", namespace, name, err))
		}

		if !target.Ready {
			return nil, rcapierrors.ServiceUnavailable(fmt.Sprintf("device %s/%s is not ready", namespace, name))
		}

		if target.AccessToken != "" {
			provided := extractDeviceToken(c.Request())
			if subtle.ConstantTimeCompare([]byte(provided), []byte(target.AccessToken)) != 1 {
				return nil, rcapierrors.Unauthorized("invalid or missing device access token")
			}
		}

		addr := target.ControlAddress
		if channel == "stream" {
			addr = target.StreamAddress
		}

		upstreamURL := &url.URL{
			Scheme: "http",
			Host:   addr,
		}

		prefix := fmt.Sprintf("/namespaces/%s/devices/%s/%s", namespace, name, channel)

		trimmedPath := strings.TrimPrefix(c.Request().URL.Path, prefix)
		if trimmedPath == "" {
			trimmedPath = "/"
		}

		proxy := &httputil.ReverseProxy{
			Transport:     s.insecureTransport,
			FlushInterval: -1,
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(upstreamURL)
				pr.Out.URL.Path = trimmedPath
				pr.Out.URL.RawPath = ""

				pr.Out.Host = addr
				if channel == "control" && target.AccessToken != "" {
					pr.Out.Header.Set("Authorization", "Bearer "+target.AccessToken)
				}
			},
		}

		proxy.ServeHTTP(c.Response(), c.Request())

		return nil, nil
	})
}

func extractDeviceToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if tok, ok := strings.CutPrefix(auth, "Bearer "); ok {
		return strings.TrimSpace(tok)
	}

	return strings.TrimSpace(r.URL.Query().Get("t"))
}
