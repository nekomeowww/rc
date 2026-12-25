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
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testCmdCtl      = "ctl"
	testCmdRuntime  = "runtime"
	testCmdSimtouch = "simtouch"
	testCmdLaunch   = "launch"
	testBundleID    = "com.example.app"
	testPhoneFlag   = "--phone"
	testPhone       = "device-a64-iphone-duo"
)

func TestCLI(t *testing.T) {
	t.Parallel()

	const (
		exampleDataDir   = "/tmp/example-x86sim/data"
		exampleCacheDir  = "/tmp/example-x86sim/cache"
		exampleDeviceDir = "/tmp/example-x86sim/data/var/device-a64-duo"
	)

	cli := NewCLI(
		WithExecutable(DefaultExecutable),
		WithCLIDataDir(exampleDataDir),
		WithCLICacheDir(exampleCacheDir),
		WithCLIDeviceDir(exampleDeviceDir),
	)

	t.Run("builds runtime, device, fidelity, and boot commands with shared env", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdRuntime,
			"fetch",
			"24A00001",
		}, cli.BuildRuntimeFetchCommand("24A00001").Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdRuntime,
			"list",
			"ios",
		}, cli.BuildRuntimeListCommand(PlatformIOS).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdRuntime,
			"list",
			"ios",
			"--json",
		}, cli.BuildRuntimeListCommand(PlatformIOS, WithRuntimeListJSON()).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"device",
			"create",
			"--model",
			"iPhone Duo",
			"iphone-duo",
		}, cli.BuildDeviceCreateCommand("iPhone Duo", "iphone-duo").Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"device",
			"delete",
			"duo",
			"--stop",
		}, cli.BuildDeviceDeleteCommand("duo", WithStopBeforeDelete()).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"fidelity",
			"high",
		}, cli.BuildSetFidelityCommand(FidelityHigh).Args())

		boot := cli.BuildBootCommand()
		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdCtl,
			"boot",
		}, boot.Args())
		assert.Equal(t, map[string]string{
			"A64_DEVICE":    exampleDeviceDir,
			"A64_KEEP":      "1",
			"SECS":          "0",
			"X86SIM_CACHE":  exampleCacheDir,
			"X86SIM_DATA":   exampleDataDir,
			"X86SIM_DEVICE": exampleDeviceDir,
		}, boot.Env())

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdCtl,
			"boot",
			"--stop",
		}, cli.BuildStopBootCommand().Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"serve",
			"run",
			"--listen",
			"0.0.0.0:7380",
		}, cli.BuildServeRunCommand("0.0.0.0:7380").Args())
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
		}, cli.BuildPressButtonCommand(ButtonSide, time.Second).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdCtl,
			testCmdSimtouch,
			"raw",
			"hinge 180 500",
		}, cli.BuildSetHingeAngleCommand(180, 500*time.Millisecond).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdCtl,
			testCmdSimtouch,
			"raw",
			"hinge 90 300",
		}, cli.BuildSetHingeAngleCommand(90, 0).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdCtl,
			testCmdSimtouch,
			"orientation",
			"landscapeRight",
		}, cli.BuildSetOrientationCommand(OrientationLandscapeRight).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"wait",
			"home",
			"90",
		}, cli.BuildWaitHomeCommand(90*time.Second).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"wait",
			"home",
			"180",
		}, cli.BuildWaitHomeCommand(0).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"aot",
			"status",
		}, cli.BuildAOTStatusCommand().Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"aot",
			"update",
		}, cli.BuildAOTUpdateCommand().Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"recover",
			"duo",
			"--service",
			"backboardd",
			"--wait",
			"60",
		}, cli.BuildRecoverCommand("duo", "backboardd", 60*time.Second).Args())
	})

	t.Run("builds app lifecycle and rcodesign commands", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, []string{
			DefaultExecutable,
			"install",
			"/tmp/example/App.app",
		}, cli.BuildInstallCommand("/tmp/example/App.app").Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			"terminate",
			testBundleID,
		}, cli.BuildTerminateCommand(testBundleID).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdLaunch,
			testBundleID,
		}, cli.BuildLaunchCommand(testBundleID).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			testCmdLaunch,
			testBundleID,
			"--debug",
			"--mode=test",
		}, cli.BuildLaunchCommand(testBundleID, "--debug", "--mode=test").Args())

		phoneCLI := NewCLI(WithCLIPhone(testPhone))

		assert.Equal(t, []string{
			DefaultExecutable,
			testPhoneFlag,
			testPhone,
			"install",
			"/tmp/example/App.app",
		}, phoneCLI.BuildInstallCommand("/tmp/example/App.app").Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			testPhoneFlag,
			testPhone,
			"terminate",
			testBundleID,
		}, phoneCLI.BuildTerminateCommand(testBundleID).Args())

		assert.Equal(t, []string{
			DefaultExecutable,
			testPhoneFlag,
			testPhone,
			testCmdLaunch,
			testBundleID,
		}, phoneCLI.BuildLaunchCommand(testBundleID).Args())

		assert.Equal(t, []string{
			DefaultRCodesignExecutable,
			"sign",
			"--binary-identifier",
			testBundleID,
			"--entitlements-xml-file",
			"/tmp/rc-install/entitlements.plist",
			"/tmp/rc-install/payload/App.app/App",
		}, BuildRCodesignSignCommand(
			"",
			testBundleID,
			"/tmp/rc-install/entitlements.plist",
			"/tmp/rc-install/payload/App.app/App",
		).Args())

		assert.Equal(t, []string{
			"/custom/rcodesign",
			"sign",
			"/tmp/rc-install/payload/App.app/App",
		}, BuildRCodesignSignCommand(
			"/custom/rcodesign",
			"",
			"",
			"/tmp/rc-install/payload/App.app/App",
		).Args())
	})

	t.Run("parses fidelity and asset links", func(t *testing.T) {
		t.Parallel()

		f, err := ParseFidelity("High")
		require.NoError(t, err)
		assert.Equal(t, FidelityHigh, f)

		_, err = ParseFidelity("ultra")
		require.ErrorIs(t, err, ErrInvalidArgument)

		link, err := ParseAssetLink("/mnt/applesim=" + legacyDataPrefix + "/applesim")
		require.NoError(t, err)
		assert.Equal(t, AssetLink{
			SourcePath: filepath.FromSlash("/mnt/applesim"),
			TargetPath: filepath.FromSlash(legacyDataPrefix + "/applesim"),
		}, link)

		_, err = ParseAssetLink("/mnt/applesim")
		require.ErrorIs(t, err, ErrInvalidArgument)

		assert.Equal(t, "iphone-17-pro", SanitizeDeviceSlug("iPhone 17 Pro"))
		assert.Equal(t, "default", SanitizeDeviceSlug("   "))
	})
}

func TestDeviceDirName(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// x86sim cuts the slug in a device directory name to 24 characters.
	// DeviceDirName returned the full slug. For models with longer names,
	// `--phone` failed with "no device", and rc-kube did not find the device that
	// it created before a restart.
	//
	// DeviceDirName now cuts the slug in the same way.
	for _, tt := range []struct {
		name  string
		model string
		want  string
	}{
		{
			name:  "keeps a short name",
			model: "iPhone Duo",
			want:  "device-a64-iphone-duo",
		},
		{
			name:  "keeps a slug of 24 characters",
			model: "iPhone SE (3rd generation)",
			want:  "device-a64-iphone-se-3rd-generation",
		},
		{
			name:  "cuts a longer slug to 24 characters",
			model: "iPad Pro (12.9-inch) (6th generation)",
			want:  "device-a64-ipad-pro-12-9-inch-6th-g",
		},
		{
			name:  "removes a dash at the cut",
			model: "iPad Pro (12.9-inch) Mini (M9)",
			want:  "device-a64-ipad-pro-12-9-inch-mini",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, DeviceDirName(tt.model))
		})
	}
}
