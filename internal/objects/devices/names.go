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
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
)

const (
	LabelDeviceName   = metadata.LabelDevice
	LabelWarmPoolName = metadata.LabelDeviceWarmPool

	AnnotationWarmPoolPVC                 = metadata.AnnotationDeviceWarmPoolPVC
	AnnotationWarmPoolInternalTokenSecret = metadata.AnnotationDeviceWarmPoolInternalTokenSecret

	LabelDeviceDefinition   = metadata.LabelDeviceDefinition
	LabelWarmPoolState      = metadata.LabelDeviceWarmPoolState
	LabelWorkspaceDevices   = metadata.LabelDeviceWorkspace
	AnnotationPoolKeyDigest = metadata.AnnotationDevicePoolKeyDigest

	// WarmPoolStateAvailable marks a warm replica that a Device may claim.
	WarmPoolStateAvailable = "available"
	// WarmPoolStateClaimed marks a warm replica, and its companions, that a
	// Device claimed.
	WarmPoolStateClaimed = "claimed"

	WorkspaceDevicesManifestKey = "manifest.json"

	maxPortNameLength = 15
	portNameHashBytes = 3
)

func formatPortName(name string) string {
	clean := k8sutils.FormatDNS1123LabelWithHash("p-"+name, "")
	if len(clean) <= maxPortNameLength {
		return clean
	}

	sum := sha256.Sum256([]byte(name))
	hash := hex.EncodeToString(sum[:portNameHashBytes])
	maxPrefix := maxPortNameLength - 1 - len(hash)

	prefix := strings.TrimRight(clean[:maxPrefix], "-")
	if prefix == "" {
		return "p-" + hash
	}

	return prefix + "-" + hash
}

func DevicePodName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "")
}

func DeviceServiceName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "")
}

func DeviceTokenSecretName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "-token")
}

func DeviceInternalTokenSecretName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "-internal-token")
}

func DeviceStatePVCName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "-state")
}

func WorkspaceDevicesSecretName(workspaceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-workspace-"+workspaceName, "-devices")
}

func assetVolumeName(assetName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("asset-"+assetName, "")
}

func WarmReplicaPodName(poolName, suffix string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-dwp-"+poolName, "-"+suffix)
}

func WarmReplicaPVCName(poolName, suffix string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-dwp-"+poolName, "-"+suffix+"-state")
}

func WarmReplicaTokenSecretName(poolName, suffix string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-dwp-"+poolName, "-"+suffix+"-internal-token")
}

// kindDeviceWarmPool is the Kind of DeviceWarmPool owners.
const kindDeviceWarmPool = "DeviceWarmPool"
