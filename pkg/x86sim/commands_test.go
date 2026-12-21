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

package x86sim

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testCmdCtl      = "ctl"
	testCmdSimtouch = "simtouch"
)

func TestCLI(t *testing.T) {
	t.Parallel()

	cli := NewCLI(
		WithExecutable(DefaultExecutable),
		WithCLIDataDir("/var/lib/rc-device/x86sim"),
		WithCLICacheDir("/var/lib/rc-device/cache/x86sim"),
		WithCLIDeviceDir("/var/lib/rc-device/x86sim/var/device-a64-duo"),
	)

	t.Run("builds runtime, device, fidelity, and boot commands with shared env", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, []string{
			DefaultExecutable,
			"runtime",
			"fetch",
			"24B91016s",
		}, cli.RuntimeFetch("24B91016s").Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"device",
			"create",
			"--model",
			"iPhone Duo",
			"iphone-duo",
		}, cli.DeviceCreate("iPhone Duo", "iphone-duo").Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"fidelity",
			"high",
		}, cli.SetFidelity(FidelityHigh).Args())

		boot := cli.Boot()
		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdCtl,
			"boot",
		}, boot.Args())
		assert.Equal(t, map[string]string{
			"A64_DEVICE":    "/var/lib/rc-device/x86sim/var/device-a64-duo",
			"A64_KEEP":      "1",
			"SECS":          "0",
			"X86SIM_CACHE":  "/var/lib/rc-device/cache/x86sim",
			"X86SIM_DATA":   "/var/lib/rc-device/x86sim",
			"X86SIM_DEVICE": "/var/lib/rc-device/x86sim/var/device-a64-duo",
		}, boot.Env())

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdCtl,
			"boot",
			"--stop",
		}, cli.BootStop().Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"serve",
			"run",
			"--listen",
			"0.0.0.0:7380",
		}, cli.ServeRun("0.0.0.0:7380").Args())
	})

	t.Run("builds hardware control, wait, and AOT commands", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdCtl,
			testCmdSimtouch,
			"button",
			"side",
			"1000",
		}, cli.PressButton(ButtonSide, time.Second).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdCtl,
			testCmdSimtouch,
			"raw",
			"hinge 180 300",
		}, cli.SetHingeAngle(180, 0).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdCtl,
			testCmdSimtouch,
			"orientation",
			"landscapeRight",
		}, cli.SetOrientation(OrientationLandscapeRight).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"wait",
			"home",
			"90",
		}, cli.WaitHome(90*time.Second).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"aot",
			"status",
		}, cli.AOTStatus().Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"aot",
			"update",
		}, cli.AOTUpdate().Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"recover",
			"duo",
			"--service",
			"backboardd",
			"--wait",
			"60",
		}, cli.Recover("duo", "backboardd", 60*time.Second).Args())
	})

	t.Run("parses fidelity and asset links", func(t *testing.T) {
		t.Parallel()

		f, err := ParseFidelity("High")
		require.NoError(t, err)
		assert.Equal(t, FidelityHigh, f)

		_, err = ParseFidelity("ultra")
		require.ErrorIs(t, err, ErrInvalidArgument)

		link, err := ParseAssetLink("/mnt/applesim=/root/.local/share/x86sim/applesim")
		require.NoError(t, err)
		assert.Equal(t, AssetLink{
			SourcePath: "/mnt/applesim",
			TargetPath: "/root/.local/share/x86sim/applesim",
		}, link)

		_, err = ParseAssetLink("/mnt/applesim")
		require.ErrorIs(t, err, ErrInvalidArgument)

		assert.Equal(t, "iphone-17-pro", SanitizeDeviceSlug("iPhone 17 Pro"))
		assert.Equal(t, "default", SanitizeDeviceSlug("   "))
	})
}
