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
	"os"
	"strings"
)

const devDir = "/dev"

// newBlockDevicesCheck confirms Block volume support: each named in-Pod path
// is a block device, or, when no path is named, at least one block device
// exists directly under /dev. It records each device's size and read-only
// flag from sysfs.
func newBlockDevicesCheck(paths []string) func(context.Context, *Host) (Facts, error) {
	return func(_ context.Context, host *Host) (Facts, error) {
		var facts Facts

		targets := paths
		if len(targets) == 0 {
			found, err := listBlockDevices(host)
			if err != nil {
				return facts, err
			}

			if len(found) == 0 {
				return facts, missing("no block device under " + devDir)
			}

			targets = found
		}

		for _, abs := range targets {
			node, err := requireNode(host, abs, NodeTypeBlockDevice)
			if err != nil {
				return facts, err
			}

			facts.Instances = append(facts.Instances, describeBlockDevice(host, abs, node))
		}

		return facts, nil
	}
}

func listBlockDevices(host *Host) ([]string, error) {
	entries, err := os.ReadDir(host.path(devDir))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", devDir, err)
	}

	var found []string

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		abs := devDir + "/" + entry.Name()

		node, err := host.Kernel().Stat(host.path(abs))
		if err == nil && node.Type == NodeTypeBlockDevice {
			found = append(found, abs)
		}
	}

	return found, nil
}

// describeBlockDevice reads the sysfs attributes of a block device. A
// missing attribute is left out: sysfs is not mounted in every Pod.
//
// Source: https://github.com/torvalds/linux/blob/v6.12/Documentation/ABI/testing/sysfs-dev
// (/sys/dev/block/<major>:<minor> links to the device's sysfs directory) and
// https://github.com/torvalds/linux/blob/v6.12/block/genhd.c#L937-L1054
// NOTICE: "size" counts 512-byte sectors whatever the logical block size
// (part_size_show prints bdev_nr_sectors); "ro" is 1 for a read-only device.
func describeBlockDevice(host *Host, abs string, node Node) map[string]string {
	instance := map[string]string{
		factPath:   abs,
		factDevice: deviceNumber(node),
	}
	sysfs := "/sys/dev/block/" + deviceNumber(node)

	size, err := host.readFile(sysfs + "/size")
	if err == nil {
		instance["sectors"] = strings.TrimSpace(string(size))
	}

	readOnly, err := host.readFile(sysfs + "/ro")
	if err == nil {
		instance["readOnly"] = strings.TrimSpace(string(readOnly))
	}

	return instance
}
