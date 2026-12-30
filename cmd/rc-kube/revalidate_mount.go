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
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/common/hotmount"
)

// newRevalidateMountCommand returns the `rc-kube revalidate-mount`
// subcommand. rc-node runs it in the Workspace runtime container through CRI
// ExecSync after it detaches a hot mount on the host.
func newRevalidateMountCommand() *cobra.Command {
	var mountPath string

	cmd := &cobra.Command{
		Use:   hotmount.RevalidateSubcommand,
		Short: "Read a detached hot-mount point so the sandbox drops its cached view",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return revalidateMount(cmd.ErrOrStderr(), mountPath)
		},
	}

	cmd.Flags().StringVar(&mountPath, hotmount.RevalidateFlagPath, "", "Absolute path of the mount point to read")

	_ = cmd.MarkFlagRequired(hotmount.RevalidateFlagPath)

	return cmd
}

// revalidateMount looks up mountPath and, when it is a directory, reads its
// entries once. Under Kata (virtiofs) and gVisor (gofer) the lookup and the
// directory read make the sandbox revalidate its cached dentries, so it drops
// the view of a mount that rc-node detached on the host (evidence note of ADR
// 0018). The command reports only bad usage: a missing path, a denied read,
// or any other file system error is the expected state after a detach, or one
// rc-node detects through its holder check, so it is logged and ignored.
func revalidateMount(log io.Writer, mountPath string) error {
	if !filepath.IsAbs(mountPath) {
		return errors.New("--" + hotmount.RevalidateFlagPath + " must be an absolute path")
	}

	// Lstat, so a symlink the tenant put at the mount point is not followed.
	info, err := os.Lstat(mountPath)
	if err != nil {
		_, _ = fmt.Fprintf(log, "Could not look up %s: %v\n", mountPath, err)

		return nil
	}

	if !info.IsDir() {
		return nil
	}

	_, err = os.ReadDir(mountPath)
	if err != nil {
		_, _ = fmt.Fprintf(log, "Could not read %s: %v\n", mountPath, err)
	}

	return nil
}
