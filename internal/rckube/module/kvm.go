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

package module

import (
	"context"
	"errors"
	"fmt"
	"strconv"
)

const kvmNode = "/dev/kvm"

// Source: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/kvm.h#L17
// NOTICE: the header says KVM_API_VERSION changes only with an incompatible
// interface, so any other answer means a KVM that rc does not know.
const kvmAPIVersion = 12

// checkKVM confirms a usable KVM device: /dev/kvm is a character device that
// opens read-write and answers KVM_GET_API_VERSION with 12.
func checkKVM(_ context.Context, host *Host) (Facts, error) {
	node, err := requireNode(host, kvmNode, NodeTypeCharDevice)
	if err != nil {
		return Facts{}, err
	}

	facts := Facts{Attributes: map[string]string{factDevice: deviceNumber(node)}}

	version, err := host.Kernel().KVMAPIVersion(host.path(kvmNode))
	if errors.Is(err, ErrDenied) {
		return facts, missing("cannot use " + kvmNode + ": " + err.Error())
	}

	if err != nil {
		return facts, err
	}

	facts.Attributes["apiVersion"] = strconv.Itoa(version)
	if version != kvmAPIVersion {
		return facts, missing(fmt.Sprintf("%s reports KVM API version %d, want %d", kvmNode, version, kvmAPIVersion))
	}

	return facts, nil
}
