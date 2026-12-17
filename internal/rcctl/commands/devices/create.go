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
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
)

type createOptions struct {
	definition       string
	warmPool         string
	image            string
	runtimeClassName string
	fidelity         string
	gpuCount         uint32
	gpuVRAM          string
	deviceClassName  string
	storageClass     string
	storageSize      string
	workspaces       []string
	imagePullSecrets []string
	idleTimeout      time.Duration
	wait             bool
	timeout          time.Duration
}

func newCreateCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	opts := createOptions{
		wait:    true,
		timeout: 5 * time.Minute,
	}

	cmd := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a managed Device from a DeviceDefinition",
		Example: `  # Create a device from a definition listed by 'rcctl devices list-possible'
  rcctl devices create ios-dev -d iphone-duo-ios-27-2 --storage-class local-path

  # Claim a pre-booted device from a warm pool and attach it to a Workspace
  rcctl devices create ios-dev -d iphone-duo-ios-27-2 --warm-pool iphone-duo-warm --workspace ws-dev`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return runCreateDevice(cmd.Context(), clusterClient.Kube, namespace, args[0], opts, cmd)
		},
	}

	cmd.Flags().StringVarP(&opts.definition, "definition", "d", "", "DeviceDefinition name (run 'rcctl devices list-possible' to see available profiles)")
	cmd.Flags().StringVar(&opts.warmPool, "warm-pool", "", "Same-namespace DeviceWarmPool name to claim a pre-booted Pod from")
	cmd.Flags().StringVar(&opts.image, "image", "", "Override runtime container image")
	cmd.Flags().StringVar(&opts.runtimeClassName, "runtime-class", "", "Override Kubernetes RuntimeClassName")
	cmd.Flags().StringVar(&opts.fidelity, "fidelity", "", "Override graphics rendering quality: Fast (higher FPS) or High (full shaders)")
	cmd.Flags().Uint32Var(&opts.gpuCount, "gpu", 0, "GPU count")
	cmd.Flags().StringVar(&opts.gpuVRAM, "gpu-vram", "", "Per-GPU VRAM (for example 3Gi)")
	cmd.Flags().StringVar(&opts.deviceClassName, "device-class", "", "Kubernetes DRA DeviceClass name for GPU allocation")
	cmd.Flags().StringVar(&opts.storageClass, "storage-class", "", "StorageClass for writable device state PVC")
	cmd.Flags().StringVar(&opts.storageSize, "size", "", "Writable state PVC size (for example 10Gi)")
	cmd.Flags().StringArrayVar(&opts.workspaces, "workspace", nil, "Attach Device to a same-namespace Workspace; repeatable")
	cmd.Flags().StringArrayVar(&opts.imagePullSecrets, "image-pull-secret", nil, "ImagePullSecret name; repeatable")
	cmd.Flags().DurationVar(&opts.idleTimeout, "idle-timeout", 0, "Suspend Device after inactivity duration")
	cmd.Flags().BoolVar(&opts.wait, "wait", true, "Wait with a progress spinner until the Device is Ready")
	cmd.Flags().DurationVar(&opts.timeout, "timeout", 5*time.Minute, "Maximum time to wait for Device readiness")

	_ = cmd.MarkFlagRequired("definition")

	return cmd
}

func runCreateDevice(
	ctx context.Context,
	kube client.Client,
	namespace string,
	name string,
	opts createOptions,
	cmd *cobra.Command,
) error {
	var def devicesv1alpha1.DeviceDefinition

	err := kube.Get(ctx, types.NamespacedName{Name: opts.definition}, &def)
	if err != nil {
		return fmt.Errorf("get DeviceDefinition %q: %w", opts.definition, err)
	}

	dev, err := buildDeviceFromOptions(namespace, name, &def, opts)
	if err != nil {
		return err
	}

	err = kube.Create(ctx, dev)
	if err != nil {
		return fmt.Errorf("create Device %s: %w", name, err)
	}

	if !opts.wait {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created Device %s/%s\n", namespace, name)

		return nil
	}

	waitCtx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()

	spinner := progress.Start(cmd.ErrOrStderr(), "Provisioning Device "+name)
	defer spinner.Stop()

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		var current devicesv1alpha1.Device

		getErr := kube.Get(waitCtx, types.NamespacedName{Namespace: namespace, Name: name}, &current)
		if getErr == nil {
			if current.Status.Phase == devicesv1alpha1.DevicePhaseFailed {
				readyCond := meta.FindStatusCondition(current.Status.Conditions, devicesv1alpha1.DeviceConditionReady)
				msg := "Device failed"
				if readyCond != nil && readyCond.Message != "" {
					msg = readyCond.Message
				}

				return fmt.Errorf("device %s failed: %s", name, msg)
			}

			if meta.IsStatusConditionTrue(current.Status.Conditions, devicesv1alpha1.DeviceConditionReady) {
				spinner.Stop()

				_, _ = fmt.Fprintf(
					cmd.OutOrStdout(),
					"Device %s/%s is Ready (phase=%s, pod=%s, endpoints=%s)\n",
					namespace,
					name,
					current.Status.Phase,
					current.Status.RuntimePodName,
					formatEndpointStatusList(current.Status.Endpoints),
				)

				return nil
			}
		}

		select {
		case <-waitCtx.Done():
			return fmt.Errorf("timed out waiting for Device %s to become Ready: %w", name, waitCtx.Err())
		case <-ticker.C:
		}
	}
}

func buildDeviceFromOptions(
	namespace string,
	name string,
	def *devicesv1alpha1.DeviceDefinition,
	opts createOptions,
) (*devicesv1alpha1.Device, error) {
	spec := devicesv1alpha1.DeviceSpec{
		DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{
			Name: opts.definition,
		},
		WarmPoolName: opts.warmPool,
		DesiredState: devicesv1alpha1.DeviceDesiredStateRunning,
		Image:        opts.image,
	}

	if opts.runtimeClassName != "" {
		rc := opts.runtimeClassName
		spec.RuntimeClassName = &rc
	}

	if opts.fidelity != "" {
		fidelity := devicedef.Fidelity(opts.fidelity)
		if fidelity != devicedef.FidelityFast && fidelity != devicedef.FidelityHigh {
			return nil, fmt.Errorf("invalid --fidelity %q (expected Fast or High)", opts.fidelity)
		}

		switch def.Spec.Driver.Kind() {
		case devicedef.DriverKindX86Sim:
			spec.DriverOverride = &devicedef.DriverConfig{
				X86Sim: &devicedef.X86SimDriverConfig{
					Fidelity: fidelity,
				},
			}
		case devicedef.DriverKindPeachSim:
			spec.DriverOverride = &devicedef.DriverConfig{
				PeachSim: &devicedef.PeachSimDriverConfig{
					Fidelity: fidelity,
				},
			}
		case devicedef.DriverKindAndroid, devicedef.DriverKindQEMU, devicedef.DriverKindExternal, devicedef.DriverKindUnset:
			return nil, fmt.Errorf("--fidelity is not supported for driver %q", def.Spec.Driver.Kind())
		}
	}

	if opts.gpuCount > 0 || opts.gpuVRAM != "" || opts.deviceClassName != "" {
		gpu := &devicesv1alpha1.DeviceGPU{
			Count:           opts.gpuCount,
			DeviceClassName: opts.deviceClassName,
		}
		if opts.gpuVRAM != "" {
			qty, err := resource.ParseQuantity(opts.gpuVRAM)
			if err != nil {
				return nil, fmt.Errorf("parse --gpu-vram %q: %w", opts.gpuVRAM, err)
			}

			gpu.Memory = &qty
		}

		spec.GPU = gpu
	}

	if opts.storageClass != "" || opts.storageSize != "" {
		storage := &devicesv1alpha1.DeviceStorageSpec{}
		if opts.storageClass != "" {
			sc := opts.storageClass
			storage.StorageClassName = &sc
		}

		if opts.storageSize != "" {
			qty, err := resource.ParseQuantity(opts.storageSize)
			if err != nil {
				return nil, fmt.Errorf("parse --size %q: %w", opts.storageSize, err)
			}

			storage.Size = &qty
		}

		spec.Storage = storage
	}

	for _, ws := range opts.workspaces {
		if ws == "" {
			continue
		}

		spec.Attachments = append(spec.Attachments, devicesv1alpha1.DeviceWorkspaceAttachment{
			WorkspaceName: ws,
		})
	}

	for _, sec := range opts.imagePullSecrets {
		if sec == "" {
			continue
		}

		spec.ImagePullSecrets = append(spec.ImagePullSecrets, corev1.LocalObjectReference{
			Name: sec,
		})
	}

	if opts.idleTimeout > 0 {
		spec.IdleTimeout = &metav1.Duration{Duration: opts.idleTimeout}
	}

	if name == "" {
		return nil, errors.New("device name is required")
	}

	return &devicesv1alpha1.Device{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:      name,
			Namespace: namespace,
		},
		Spec: spec,
	}, nil
}
