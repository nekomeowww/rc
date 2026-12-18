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

	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
)

const (
	labelDeviceName       = "devices.rc.ayaka.io/device"
	labelDeviceDefinition = "devices.rc.ayaka.io/definition"
	labelWarmPoolName     = "devices.rc.ayaka.io/warmpool"
	labelWarmPoolState    = "devices.rc.ayaka.io/warmpool-state"
	labelWorkspaceDevices = "devices.rc.ayaka.io/workspace"

	annotationWarmPoolPVC                 = "devices.rc.ayaka.io/warmpool-pvc"
	annotationWarmPoolInternalTokenSecret = "devices.rc.ayaka.io/warmpool-internal-token-secret"
	annotationPoolKeyDigest               = "devices.rc.ayaka.io/pool-key-digest"

	warmPoolStateAvailable = "available"
	warmPoolStateClaimed   = "claimed"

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

func devicePodName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "")
}

func deviceServiceName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "")
}

func deviceTokenSecretName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "-token")
}

func deviceInternalTokenSecretName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "-internal-token")
}

func deviceStatePVCName(deviceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-device-"+deviceName, "-state")
}

func workspaceDevicesSecretName(workspaceName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-workspace-"+workspaceName, "-devices")
}

func assetVolumeName(assetName string) string {
	return k8sutils.FormatDNS1123LabelWithHash("asset-"+assetName, "")
}

func warmReplicaPodName(poolName, suffix string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-dwp-"+poolName, "-"+suffix)
}

func warmReplicaPVCName(poolName, suffix string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-dwp-"+poolName, "-"+suffix+"-state")
}

func warmReplicaTokenSecretName(poolName, suffix string) string {
	return k8sutils.FormatDNS1123LabelWithHash("rc-dwp-"+poolName, "-"+suffix+"-internal-token")
}
