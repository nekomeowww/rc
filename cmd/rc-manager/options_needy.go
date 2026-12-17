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

package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/spf13/pflag"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/yaml"

	needycontroller "github.com/nekomeowww/rc/internal/controllers/needy"
)

// NeedyOptions configures needy Actors and executor Workspaces.
type NeedyOptions struct {
	Image               string
	KVMResource         string
	KVMNodeSelector     string
	KVMTolerations      string
	KVMGroup            int64
	DaemonKVM           bool
	DaemonStorageClass  string
	GatewayBlockCIDRs   string
	NetworkPolicies     bool
	ControllerNamespace string
}

// AddFlags binds the --needy-* flags onto fs.
func (o *NeedyOptions) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Image, "needy-image", "",
		"The image that provides needy at /usr/local/bin/needy, a shell, and CA roots. "+
			"It runs the per-namespace needy daemon and Actor runners, and Workspaces copy needy from it. "+
			"Empty disables Actors and spec.needy.")
	fs.StringVar(&o.KVMResource, "needy-kvm-resource", "",
		"The extended resource that exposes /dev/kvm to Actor runner Pods, for example devices.kubevirt.io/kvm.")
	fs.StringVar(&o.KVMNodeSelector, "needy-kvm-node-selector", "",
		"Node selector of Pods that need KVM, as key=value pairs separated by commas.")
	fs.StringVar(&o.KVMTolerations, "needy-kvm-tolerations", "",
		"Tolerations of Pods that need KVM, as a JSON or YAML list of Kubernetes tolerations, "+
			`for example [{"key":"example.com/kvm","operator":"Exists","effect":"NoSchedule"}].`)
	fs.Int64Var(&o.KVMGroup, "needy-kvm-group", 0,
		"The group that owns /dev/kvm on KVM nodes. Zero adds no supplemental group.")
	fs.BoolVar(&o.DaemonKVM, "needy-daemon-kvm", false,
		"Run each needy daemon on a KVM node with the KVM device, so it can build image steps itself.")
	fs.StringVar(&o.DaemonStorageClass, "needy-daemon-storage-class", "",
		"Storage class of each needy daemon's state volume. Empty keeps the state in an emptyDir, "+
			"which loses run history and paired clients when the daemon restarts.")
	fs.StringVar(&o.GatewayBlockCIDRs, "needy-gateway-block-cidrs", "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16",
		"Address ranges the needy actor gateway refuses, separated by commas: the cluster's Pod, Service, and node ranges.")
	fs.BoolVar(&o.NetworkPolicies, "needy-network-policies", false,
		"Keep NetworkPolicies for each needy daemon and its actor runners. Needs a CNI that enforces them.")
	fs.StringVar(&o.ControllerNamespace, "needy-controller-namespace", os.Getenv("POD_NAMESPACE"),
		"The manager's namespace, whose manager Pods each needy daemon's NetworkPolicy admits. "+
			"Defaults to POD_NAMESPACE.")
}

// Build validates the needy flags and returns a NeedyConfig.
func (o *NeedyOptions) Build() (needycontroller.Config, error) {
	config, err := o.parse()
	if err != nil {
		return needycontroller.Config{}, err
	}

	if config.DaemonKVM && config.KVMResource == "" {
		return needycontroller.Config{}, errors.New("--needy-daemon-kvm requires --needy-kvm-resource")
	}

	return config, nil
}

// parse decodes flag syntax before ConfigMap merging; cross-field validation
// happens on the effective ManagerConfig rather than a partial overlay.
func (o *NeedyOptions) parse() (needycontroller.Config, error) {
	selector, err := labels.ConvertSelectorToLabelsMap(o.KVMNodeSelector)
	if err != nil {
		return needycontroller.Config{}, fmt.Errorf("--needy-kvm-node-selector: %w", err)
	}

	var parsedTolerations []corev1.Toleration
	if strings.TrimSpace(o.KVMTolerations) != "" {
		err := yaml.UnmarshalStrict([]byte(o.KVMTolerations), &parsedTolerations)
		if err != nil {
			return needycontroller.Config{}, fmt.Errorf("--needy-kvm-tolerations: %w", err)
		}
	}

	config := needycontroller.Config{
		Image:               o.Image,
		KVMResource:         corev1.ResourceName(o.KVMResource),
		KVMNodeSelector:     selector,
		KVMTolerations:      parsedTolerations,
		KVMGroup:            o.KVMGroup,
		DaemonKVM:           o.DaemonKVM,
		DaemonStorageClass:  o.DaemonStorageClass,
		NetworkPolicies:     o.NetworkPolicies,
		ControllerNamespace: o.ControllerNamespace,
	}

	for cidr := range strings.SplitSeq(o.GatewayBlockCIDRs, ",") {
		if cidr = strings.TrimSpace(cidr); cidr != "" {
			_, _, err := net.ParseCIDR(cidr)
			if err != nil {
				return needycontroller.Config{}, fmt.Errorf("--needy-gateway-block-cidrs: %w", err)
			}

			config.GatewayBlockCIDRs = append(config.GatewayBlockCIDRs, cidr)
		}
	}

	// Cross-field validation belongs to the merged ManagerConfig: the KVM
	// resource may come from the ConfigMap rather than another CLI flag.

	return config, nil
}
