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

package devices

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/pkg/deviceproto"
)

func newPortForwardCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var control bool

	cmd := &cobra.Command{
		Use:   "port-forward NAME [LOCAL[:REMOTE]]",
		Short: "Forward a local port to a Device Pod (defaults to the display stream port)",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return fmt.Errorf("connect to cluster: %w", err)
			}

			var dev devicesv1alpha1.Device

			err = clusterClient.Kube.Get(cmd.Context(), types.NamespacedName{Namespace: namespace, Name: args[0]}, &dev)
			if err != nil {
				return fmt.Errorf("get Device %s/%s: %w", namespace, args[0], err)
			}

			if dev.Status.RuntimePodName == "" {
				return fmt.Errorf("device/%s has no active runtime Pod (phase=%s)", dev.Name, dev.Status.Phase)
			}

			defaultPort := dev.Status.StreamPort
			if defaultPort <= 0 {
				defaultPort = deviceproto.DefaultStreamPort
			}

			if control {
				defaultPort = dev.Status.ControlPort
				if defaultPort <= 0 {
					defaultPort = deviceproto.DefaultControlPort
				}
			}

			portSpec := fmt.Sprintf("%d:%d", defaultPort, defaultPort)
			if len(args) == 2 {
				portSpec = args[1]
				if !strings.Contains(portSpec, ":") {
					portSpec = portSpec + ":" + strconv.Itoa(int(defaultPort))
				}
			}

			transport, upgrader, err := spdy.RoundTripperFor(clusterClient.Config)
			if err != nil {
				return fmt.Errorf("build SPDY transport: %w", err)
			}

			reqURL := clusterClient.Kubernetes.CoreV1().RESTClient().Post().
				Resource("pods").
				Namespace(namespace).
				Name(dev.Status.RuntimePodName).
				SubResource("portforward").
				URL()

			dialer := spdy.NewDialer(upgrader, &http.Client{Transport: transport}, http.MethodPost, reqURL)
			stopCh := make(chan struct{})
			readyCh := make(chan struct{})

			go func() {
				<-cmd.Context().Done()
				close(stopCh)
			}()

			fw, err := portforward.New(dialer, []string{portSpec}, stopCh, readyCh, cmd.OutOrStdout(), cmd.ErrOrStderr())
			if err != nil {
				return fmt.Errorf("create port-forwarder for device/%s: %w", dev.Name, err)
			}

			err = fw.ForwardPorts()
			if err != nil {
				return fmt.Errorf("forward ports to device/%s: %w", dev.Name, err)
			}

			return nil
		},
	}

	cmd.Flags().BoolVar(&control, "control", false, "Forward the device control API port (44773) instead of the stream port (7380)")

	return cmd
}
