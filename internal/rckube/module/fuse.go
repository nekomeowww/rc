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
)

const fuseNode = "/dev/fuse"

// Source: https://github.com/torvalds/linux/blob/v6.12/Documentation/admin-guide/devices.txt#L365
// NOTICE: /dev/fuse is the misc character device 10:229.
const (
	fuseMajor = 10
	fuseMinor = 229
)

// checkFUSE confirms a usable FUSE device: /dev/fuse is the character device
// 10:229 and opens read-write.
func checkFUSE(_ context.Context, host *Host) (Facts, error) {
	node, err := requireNode(host, fuseNode, NodeTypeCharDevice)
	if err != nil {
		return Facts{}, err
	}

	facts := Facts{Attributes: map[string]string{factDevice: deviceNumber(node)}}
	if node.Major != fuseMajor || node.Minor != fuseMinor {
		return facts, missing(fmt.Sprintf("%s is device %s, want %d:%d", fuseNode, deviceNumber(node), fuseMajor, fuseMinor))
	}

	err = host.Kernel().OpenReadWrite(host.path(fuseNode))
	if errors.Is(err, ErrDenied) {
		return facts, missing("cannot open " + fuseNode + ": " + err.Error())
	}

	return facts, err
}
