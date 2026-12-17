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
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/internal/rcctl/progress"
)

const waitPollInterval = time.Second

type createOptions struct {
	definitionName string
	warmPoolName   string
	image          string
	fidelity       string
	storageClass   string
	storageSize    string
	idleTimeout    time.Duration
	workspaces     []string
	pullSecrets    []string
	nodeSelector   map[string]string
	gpuCount       uint32
	gpuVRAM        string
	gpuResources   []string
	wait           bool
	waitTimeout    time.Duration
}

func newCreateCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var opts createOptions

	cmd := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a managed Device from a DeviceDefinition",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(opts.definitionName) == "" {
				return errors.New("--definition is required (run `rcctl devices list-possible` to see available definitions)")
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return fmt.Errorf("connect to cluster: %w", err)
			}

			device, err := buildDeviceFromOptions(namespace, args[0], opts)
			if err != nil {
				return err
			}

			err = clusterClient.Kube.Create(cmd.Context(), device)
			if err != nil {
				return fmt.Errorf("create Device %s/%s: %w", namespace, args[0], err)
			}

			if !opts.wait {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "device.devices.rc.ayaka.io/%s created\n", device.Name)
				return nil
			}

			return waitDeviceReady(cmd, clusterClient.Kube, types.NamespacedName{Namespace: namespace, Name: device.Name}, opts.waitTimeout)
		},
	}

	cmd.Flags().StringVarP(&opts.definitionName, "definition", "d", "", "DeviceDefinition name (required)")
	cmd.Flags().StringVar(&opts.warmPoolName, "warm-pool", "", "Same-namespace DeviceWarmPool name to claim a pre-booted Pod from for sub-second startup")
	cmd.Flags().StringVar(&opts.image, "image", "", "Override runtime container image")
	cmd.Flags().StringVar(&opts.fidelity, "fidelity", "", "Rendering fidelity: Fast or High")
	cmd.Flags().StringVar(&opts.storageClass, "storage-class", "", "StorageClass for writable device state PVC (prefer local NVMe)")
	cmd.Flags().StringVar(&opts.storageSize, "size", "", "Writable state PVC size (for example 10Gi)")
	cmd.Flags().DurationVar(&opts.idleTimeout, "idle-timeout", 0, "Suspend Device after inactivity duration")
	cmd.Flags().StringArrayVar(&opts.workspaces, "workspace", nil, "Attach Device to a same-namespace Workspace; repeatable")
	cmd.Flags().StringArrayVar(&opts.pullSecrets, "image-pull-secret", nil, "ImagePullSecret name for runtime and ImageVolume assets; repeatable")
	cmd.Flags().StringToStringVar(&opts.nodeSelector, "node-selector", nil, "Runtime node labels (key=value)")
	cmd.Flags().Uint32Var(&opts.gpuCount, "gpu", 0, "GPU count")
	cmd.Flags().StringVar(&opts.gpuVRAM, "gpu-vram", "", "Per-GPU VRAM (for example 3Gi)")
	cmd.Flags().StringArrayVar(&opts.gpuResources, "gpu-resource", nil, "Low-level extended resource NAME=QUANTITY; repeatable")
	cmd.Flags().BoolVar(&opts.wait, "wait", true, "Wait with a progress spinner until the Device is Ready")
	cmd.Flags().DurationVar(&opts.waitTimeout, "timeout", 5*time.Minute, "Maximum time to wait for Device readiness")

	return cmd
}

func buildDeviceFromOptions(namespace, name string, opts createOptions) (*devicesv1alpha1.Device, error) {
	device := &devicesv1alpha1.Device{
		Name:      name,
		Namespace: namespace,
		Spec: devicesv1alpha1.DeviceSpec{
			DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
				Name: strings.TrimSpace(opts.definitionName),
			},
			WarmPoolName: strings.TrimSpace(opts.warmPoolName),
			DesiredState: devicesv1alpha1.DeviceDesiredStateRunning,
			Image:        strings.TrimSpace(opts.image),
			NodeSelector: opts.nodeSelector,
		},
	}

	if opts.fidelity != "" {
		device.Spec.Fidelity = devicesv1alpha1.DeviceFidelity(opts.fidelity)
	}

	if opts.idleTimeout > 0 {
		device.Spec.IdleTimeout = &metav1.Duration{Duration: opts.idleTimeout}
	}

	if opts.storageClass != "" || opts.storageSize != "" {
		st := &devicesv1alpha1.DeviceStorageSpec{}

		if opts.storageClass != "" {
			sc := opts.storageClass
			st.StorageClassName = &sc
		}

		if opts.storageSize != "" {
			qty, err := resource.ParseQuantity(opts.storageSize)
			if err != nil {
				return nil, fmt.Errorf("parse --size: %w", err)
			}

			st.Size = &qty
		}

		device.Spec.Storage = st
	}

	if opts.gpuCount > 0 || opts.gpuVRAM != "" {
		gpu := &devicesv1alpha1.DeviceGPU{Count: opts.gpuCount}
		if opts.gpuVRAM != "" {
			qty, err := resource.ParseQuantity(opts.gpuVRAM)
			if err != nil {
				return nil, fmt.Errorf("parse --gpu-vram: %w", err)
			}

			gpu.Memory = &qty
		}

		device.Spec.GPU = gpu
	}

	for _, kv := range opts.gpuResources {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("invalid --gpu-resource %q: expected NAME=QUANTITY", kv)
		}

		qty, err := resource.ParseQuantity(strings.TrimSpace(v))
		if err != nil {
			return nil, fmt.Errorf("parse --gpu-resource %q: %w", kv, err)
		}

		if device.Spec.Resources.Requests == nil {
			device.Spec.Resources.Requests = corev1.ResourceList{}
		}

		if device.Spec.Resources.Limits == nil {
			device.Spec.Resources.Limits = corev1.ResourceList{}
		}

		resName := corev1.ResourceName(strings.TrimSpace(k))
		device.Spec.Resources.Requests[resName] = qty
		device.Spec.Resources.Limits[resName] = qty
	}

	for _, ws := range opts.workspaces {
		ws = strings.TrimSpace(ws)
		if ws != "" {
			device.Spec.Attachments = append(device.Spec.Attachments, devicesv1alpha1.DeviceWorkspaceAttachment{
				WorkspaceName: ws,
			})
		}
	}

	for _, sec := range opts.pullSecrets {
		sec = strings.TrimSpace(sec)
		if sec != "" {
			device.Spec.ImagePullSecrets = append(device.Spec.ImagePullSecrets, corev1.LocalObjectReference{Name: sec})
		}
	}

	return device, nil
}

func waitDeviceReady(cmd *cobra.Command, k8sClient client.Client, key types.NamespacedName, timeout time.Duration) error {
	indicator := progress.Start(cmd.ErrOrStderr(), fmt.Sprintf("Creating Device %s...", key.Name))
	defer indicator.Stop()

	ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
	defer cancel()

	ticker := time.NewTicker(waitPollInterval)
	defer ticker.Stop()

	for {
		var dev devicesv1alpha1.Device

		err := k8sClient.Get(ctx, key, &dev)
		if err != nil {
			return fmt.Errorf("poll Device %s: %w", key.Name, err)
		}

		readyCond := meta.FindStatusCondition(dev.Status.Conditions, devicesv1alpha1.DeviceConditionReady)
		if readyCond != nil && readyCond.Status == metav1.ConditionTrue {
			indicator.Stop()

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "device/%s is Ready (phase=%s, pod=%s, streamPort=%d)\n",
				dev.Name, dev.Status.Phase, dev.Status.RuntimePodName, dev.Status.StreamPort)

			return nil
		}

		if dev.Status.Phase == devicesv1alpha1.DevicePhaseFailed {
			msg := "device entered Failed phase"
			if readyCond != nil && readyCond.Message != "" {
				msg = readyCond.Message
			}

			return errors.New(msg)
		}

		statusMsg := fmt.Sprintf("Device %s: %s", dev.Name, dev.Status.Phase)
		if readyCond != nil && readyCond.Message != "" {
			statusMsg = fmt.Sprintf("Device %s [%s]: %s", dev.Name, dev.Status.Phase, readyCond.Message)
		}

		indicator.Update(statusMsg)

		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for Device %s to become Ready: %w", key.Name, ctx.Err())
		case <-ticker.C:
		}
	}
}
