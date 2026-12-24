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
	"fmt"
	"strconv"
	"strings"
)

const procSelfStatus = "/proc/self/status"

// Source: https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/capability.h#L153-L324
// NOTICE: golang.org/x/sys/unix defines these only on Linux;
// capabilities_linux_test.go checks that both agree.
var capabilityBits = []struct {
	name string
	bit  uint
}{
	{name: "CAP_SETGID", bit: 6},
	{name: "CAP_SETUID", bit: 7},
	{name: "CAP_NET_ADMIN", bit: 12},
	{name: "CAP_SYS_PTRACE", bit: 19},
	{name: "CAP_SYS_ADMIN", bit: 21},
	{name: "CAP_MKNOD", bit: 27},
}

const capSysAdminBit = 21

// checkCapabilities confirms what privileged nested Docker needs:
// CAP_SYS_ADMIN in the effective set. It reads the effective set because
// that is what the process can use now; the bounding set only limits what it
// could gain.
//
// Reference: proc_pid_status(5), "CapInh, CapPrm, CapEff, CapBnd, CapAmb"
// (https://man7.org/linux/man-pages/man5/proc_pid_status.5.html).
func checkCapabilities(_ context.Context, host *Host) (Facts, error) {
	facts := Facts{Attributes: make(map[string]string)}

	data, err := host.readFile(procSelfStatus)
	if err != nil {
		return facts, err
	}

	sets := make(map[string]uint64)

	for line := range strings.Lines(string(data)) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || !strings.HasPrefix(key, "Cap") {
			continue
		}

		value = strings.TrimSpace(value)

		mask, err := strconv.ParseUint(value, 16, 64)
		if err != nil {
			return facts, fmt.Errorf("parse %s in %s: %w", key, procSelfStatus, err)
		}

		sets[key] = mask
		facts.Attributes[key] = value
	}

	effective, ok := sets["CapEff"]
	if !ok {
		return facts, fmt.Errorf("%s has no CapEff line", procSelfStatus)
	}

	for _, capability := range capabilityBits {
		if effective&(1<<capability.bit) != 0 {
			facts.Flags = append(facts.Flags, capability.name)
		}
	}

	if effective&(1<<capSysAdminBit) == 0 {
		return facts, missing(fmt.Sprintf("CapEff %s lacks CAP_SYS_ADMIN", facts.Attributes["CapEff"]))
	}

	return facts, nil
}
