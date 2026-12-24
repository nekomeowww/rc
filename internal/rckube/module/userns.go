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
	"strings"
)

const (
	procSelfUIDMap       = "/proc/self/uid_map"
	procMaxUserNamespace = "/proc/sys/user/max_user_namespaces"
	// Reference: user_namespaces(7), "User and group ID mappings: uid_map and
	// gid_map" (https://man7.org/linux/man-pages/man7/user_namespaces.7.html).
	// NOTICE: the initial user namespace maps the whole 32-bit ID range onto
	// itself; any other mapping means this process already runs in a nested
	// user namespace.
	initialUIDMap = "0 0 4294967295"
)

// checkUserNamespace confirms that this process can create a user namespace,
// which unprivileged nested Docker needs. It records whether the process
// already runs in a nested user namespace and the max_user_namespaces sysctl,
// but decides only by creating one: seccomp, AppArmor, and SELinux can refuse
// the clone even when the sysctl allows it.
func checkUserNamespace(ctx context.Context, host *Host) (Facts, error) {
	facts := Facts{Attributes: make(map[string]string)}

	uidMap, err := host.readFile(procSelfUIDMap)
	if err == nil {
		mapping := strings.Join(strings.Fields(string(uidMap)), " ")
		facts.Attributes["uidMap"] = mapping
		if mapping != initialUIDMap {
			facts.Flags = append(facts.Flags, "nested")
		}
	}

	maxNamespaces, err := host.readFile(procMaxUserNamespace)
	if err == nil {
		facts.Attributes["maxUserNamespaces"] = strings.TrimSpace(string(maxNamespaces))
	}

	err = host.Kernel().CreateUserNamespace(ctx)
	if errors.Is(err, ErrDenied) {
		return facts, missing("cannot create a user namespace: " + err.Error())
	}

	if err != nil {
		return facts, err
	}

	facts.Flags = append(facts.Flags, "creatable")

	return facts, nil
}
