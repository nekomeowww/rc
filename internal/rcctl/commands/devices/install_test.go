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
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"howett.net/plist"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/x86sim"
)

type recordedExecCall struct {
	Target  processruntime.Target
	Command []string
	Stdin   []byte
}

type fakePodExecutor struct {
	mu      sync.Mutex
	calls   []recordedExecCall
	handler func(call recordedExecCall, stdout io.Writer, stderr io.Writer) error
}

func (f *fakePodExecutor) Exec(
	_ context.Context,
	target processruntime.Target,
	command []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	_ bool,
) error {
	var stdinBytes []byte
	if stdin != nil {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}

		stdinBytes = data
	}

	call := recordedExecCall{
		Target:  target,
		Command: slices.Clone(command),
		Stdin:   stdinBytes,
	}

	f.mu.Lock()
	f.calls = append(f.calls, call)
	handler := f.handler
	f.mu.Unlock()

	if handler != nil {
		return handler(call, stdout, stderr)
	}

	return nil
}

func (f *fakePodExecutor) Calls() []recordedExecCall {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.calls)
}

const (
	testInstallDeviceName  = "my-dev"
	testInstallAppPath     = "/path/to/App.app"
	testInstallSignOffFlag = "--sign=off"
	testInstallTeamIDFlag  = "--team-id"
	testInstallEntFlag     = "--entitlements"
	testInstallPhoneFlag   = "--phone"
	testInstallTeamID      = "ABCDE12345"
	testInstallEntPath     = "/tmp/App.entitlements"
	testInstallBundleID    = "com.example.demo"
	testInstallSubcmdTerm  = "terminate"
	testInstallSubcmdInst  = "install"
	testInstallRmRecursive = "-rf"
	testInstallSimDevice   = "device-a64-iphone-duo"
)

func runningX86SimDevice() *devicesv1alpha1.Device {
	return &devicesv1alpha1.Device{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:      testDeviceCLI,
			Namespace: testNamespace,
		},
		Status: devicesv1alpha1.DeviceStatus{
			Phase:          devicesv1alpha1.DevicePhaseRunning,
			Platform:       devicesv1alpha1.DevicePlatformAppleiOS,
			DriverKind:     devicedef.DriverKindX86Sim,
			RuntimePodName: testDeviceCLI + "-pod",
		},
	}
}

func runningX86SimPod() *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
			Name:      testDeviceCLI + "-pod",
			Namespace: testNamespace,
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Name: "sidecar",
					Env: []corev1.EnvVar{
						{
							Name:  deviceobj.DeviceModelEnv,
							Value: "iPhone 17",
						},
					},
				},
				{
					Name: deviceobj.DeviceRuntimeContainerName,
					Env: []corev1.EnvVar{
						{
							Name:  "RC_DEVICE_DRIVER",
							Value: "x86Sim",
						},
						{
							Name:  deviceobj.DeviceModelEnv,
							Value: "iPhone Duo",
						},
					},
				},
			},
		},
	}
}

func TestInstallCommandFlags(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name             string
		args             []string
		wantPositional   []string
		wantSignMode     signMode
		wantEntitlements string
		wantTeamID       string
		wantBundleID     string
		wantLaunch       bool
		wantNoTerminate  bool
		wantErr          string
	}{
		{
			name:           "DefaultSignOff",
			args:           []string{testInstallDeviceName, testInstallAppPath},
			wantPositional: []string{testInstallDeviceName, testInstallAppPath},
			wantSignMode:   signModeOff,
		},
		{
			name:           "ShortFlagBeforeSource",
			args:           []string{testInstallDeviceName, "-s", testInstallAppPath},
			wantPositional: []string{testInstallDeviceName, testInstallAppPath},
			wantSignMode:   signModeAuto,
		},
		{
			name:           "ShortFlagAfterSource",
			args:           []string{testInstallDeviceName, testInstallAppPath, "-s"},
			wantPositional: []string{testInstallDeviceName, testInstallAppPath},
			wantSignMode:   signModeAuto,
		},
		{
			name:           "LongFlagEqualsAuto",
			args:           []string{testInstallDeviceName, "--sign=auto", testInstallAppPath},
			wantPositional: []string{testInstallDeviceName, testInstallAppPath},
			wantSignMode:   signModeAuto,
		},
		{
			name:           "LongFlagWithoutValueDefaultsToAuto",
			args:           []string{testInstallDeviceName, "--sign", testInstallAppPath},
			wantPositional: []string{testInstallDeviceName, testInstallAppPath},
			wantSignMode:   signModeAuto,
		},
		{
			name:           "LongFlagEqualsForce",
			args:           []string{testInstallDeviceName, "--sign=force", testInstallAppPath},
			wantPositional: []string{testInstallDeviceName, testInstallAppPath},
			wantSignMode:   signModeForce,
		},
		{
			name:           "LongFlagEqualsOff",
			args:           []string{testInstallDeviceName, testInstallSignOffFlag, testInstallAppPath},
			wantPositional: []string{testInstallDeviceName, testInstallAppPath},
			wantSignMode:   signModeOff,
		},
		{
			name:    "InvalidSignMode",
			args:    []string{testInstallDeviceName, "--sign=invalid", testInstallAppPath},
			wantErr: `invalid --sign mode "invalid"`,
		},
		{
			name:             "EntitlementsImpliesAutoSign",
			args:             []string{testInstallDeviceName, testInstallAppPath, testInstallEntFlag, testInstallEntPath},
			wantPositional:   []string{testInstallDeviceName, testInstallAppPath},
			wantSignMode:     signModeAuto,
			wantEntitlements: testInstallEntPath,
		},
		{
			name:           "TeamIDImpliesAutoSign",
			args:           []string{testInstallDeviceName, testInstallAppPath, testInstallTeamIDFlag, testInstallTeamID},
			wantPositional: []string{testInstallDeviceName, testInstallAppPath},
			wantSignMode:   signModeAuto,
			wantTeamID:     testInstallTeamID,
		},
		{
			name:             "ExplicitSignOffOverridesEntitlementsImplication",
			args:             []string{testInstallDeviceName, testInstallAppPath, testInstallEntFlag, testInstallEntPath, testInstallSignOffFlag},
			wantPositional:   []string{testInstallDeviceName, testInstallAppPath},
			wantSignMode:     signModeOff,
			wantEntitlements: testInstallEntPath,
		},
		{
			name:           "ExplicitSignOffOverridesTeamIDImplication",
			args:           []string{testInstallDeviceName, testInstallAppPath, testInstallTeamIDFlag, testInstallTeamID, testInstallSignOffFlag},
			wantPositional: []string{testInstallDeviceName, testInstallAppPath},
			wantSignMode:   signModeOff,
			wantTeamID:     testInstallTeamID,
		},
		{
			name:    "InvalidTeamIDRejected",
			args:    []string{testInstallDeviceName, testInstallAppPath, testInstallTeamIDFlag, "BAD.TEAM"},
			wantErr: "invalid --team-id",
		},
		{
			name:            "LaunchBundleIDAndNoTerminate",
			args:            []string{testInstallDeviceName, "-s", testInstallAppPath, "--bundle-id", "com.example.override", "--launch", "--no-terminate"},
			wantPositional:  []string{testInstallDeviceName, testInstallAppPath},
			wantSignMode:    signModeAuto,
			wantBundleID:    "com.example.override",
			wantLaunch:      true,
			wantNoTerminate: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cmd := newInstallCommand(&kubeconfig.Flags{})
			require.NoError(t, cmd.ParseFlags(tc.args))

			signVal, err := cmd.Flags().GetString("sign")
			require.NoError(t, err)
			entVal, err := cmd.Flags().GetString("entitlements")
			require.NoError(t, err)
			teamVal, err := cmd.Flags().GetString("team-id")
			require.NoError(t, err)
			bundleVal, err := cmd.Flags().GetString("bundle-id")
			require.NoError(t, err)
			launchVal, err := cmd.Flags().GetBool("launch")
			require.NoError(t, err)
			noTermVal, err := cmd.Flags().GetBool("no-terminate")
			require.NoError(t, err)

			resolved, err := resolveInstallOptions(installOptions{
				sign:         signVal,
				signChanged:  cmd.Flags().Changed("sign"),
				entitlements: entVal,
				teamID:       teamVal,
				bundleID:     bundleVal,
				launch:       launchVal,
				noTerminate:  noTermVal,
			})
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.wantPositional, cmd.Flags().Args())
			assert.Equal(t, tc.wantSignMode, resolved.signMode)
			assert.Equal(t, tc.wantEntitlements, resolved.entitlements)
			assert.Equal(t, tc.wantTeamID, resolved.teamID)
			assert.Equal(t, tc.wantBundleID, resolved.bundleID)
			assert.Equal(t, tc.wantLaunch, resolved.launch)
			assert.Equal(t, tc.wantNoTerminate, resolved.noTerminate)
		})
	}
}

func TestPackInstallTarFiltering(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	appDir := filepath.Join(tmpDir, "Demo.app")
	writeTestAppBundle(t, appDir, testInstallBundleID, "Demo", plist.XMLFormat, buildTestMachO64(t, nil))

	// Seed macOS AppleDouble and Finder metadata files that must be skipped.
	require.NoError(t, os.WriteFile(filepath.Join(appDir, ".DS_Store"), []byte("junk"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "._Info.plist"), []byte("appledouble"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(appDir, "__MACOSX", "nested"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "__MACOSX", "nested", "trash"), []byte("junk"), 0o600))

	// Seed nested .appex plugin alongside an AppleDouble sibling (which breaks installd).
	appexDir := filepath.Join(appDir, "PlugIns", "NotificationService.appex")
	require.NoError(t, os.MkdirAll(appexDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(appexDir, "NotificationService"), []byte("exec"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(appexDir, ".DS_Store"), []byte("junk"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "PlugIns", "._NotificationService.appex"), []byte("appledouble"), 0o600))

	// Seed a framework symlink when supported on the host OS.
	frameworkDir := filepath.Join(appDir, "Frameworks", "Demo.framework")
	require.NoError(t, os.MkdirAll(filepath.Join(frameworkDir, "Versions", "A"), 0o755))

	createdSymlink := false
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Symlink("Versions/A", filepath.Join(frameworkDir, "Current")))

		createdSymlink = true
	}

	var tarBuf bytes.Buffer

	entXML := []byte("<plist version=\"1.0\"><dict/></plist>")
	require.NoError(t, packInstallTar(&tarBuf, appDir, "Demo.app", entXML))

	entries := make(map[string]*tar.Header)
	tr := tar.NewReader(&tarBuf)

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}

		require.NoError(t, err)

		entries[hdr.Name] = hdr
	}

	assert.Contains(t, entries, "entitlements.plist")
	assert.Contains(t, entries, "payload/Demo.app/")
	assert.Contains(t, entries, "payload/Demo.app/Info.plist")
	assert.Contains(t, entries, "payload/Demo.app/Demo")
	assert.Contains(t, entries, "payload/Demo.app/PlugIns/NotificationService.appex/NotificationService")

	// Verify AppleDouble, .DS_Store, and __MACOSX entries were completely stripped.
	for name := range entries {
		assert.NotContains(t, name, ".DS_Store", "tar must skip .DS_Store: %s", name)
		assert.NotContains(t, name, "._", "tar must skip AppleDouble entries: %s", name)
		assert.NotContains(t, name, "__MACOSX", "tar must skip __MACOSX entries: %s", name)
	}

	if runtime.GOOS != "windows" {
		assert.Equal(t, int64(0o755), entries["payload/Demo.app/Demo"].Mode&0o777, "preserve executable permission")
		assert.Equal(t, int64(0o755), entries["payload/Demo.app/PlugIns/NotificationService.appex/NotificationService"].Mode&0o777, "preserve nested appex executable permission")
	}

	if createdSymlink {
		linkHdr, ok := entries["payload/Demo.app/Frameworks/Demo.framework/Current"]
		require.True(t, ok, "symlink entry must be present")
		assert.Equal(t, byte(tar.TypeSymlink), linkHdr.Typeflag)
		assert.Equal(t, "Versions/A", linkHdr.Linkname)
	}
}

func TestRunInstallDevice(t *testing.T) {
	t.Parallel()

	t.Run("LocalAppWithAssistedSigningTerminateInstallLaunchAndCleanup", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		appDir := filepath.Join(tmpDir, "Demo.app")
		writeTestAppBundle(t, appDir, testInstallBundleID, "Demo", plist.XMLFormat, buildTestMachO64(t, nil))
		require.NoError(t, os.WriteFile(filepath.Join(appDir, "._Demo"), []byte("appledouble"), 0o600))

		entPath := filepath.Join(tmpDir, "Demo.entitlements")
		entXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>com.apple.developer.associated-domains</key>
	<array>
		<string>applinks:demo.example.com</string>
	</array>
</dict>
</plist>`
		require.NoError(t, os.WriteFile(entPath, []byte(entXML), 0o600))

		fakeClient := k8stest.NewFakeClient(t, runningX86SimDevice(), runningX86SimPod())
		executor := &fakePodExecutor{
			handler: func(call recordedExecCall, stdout io.Writer, _ io.Writer) error {
				if slices.Contains(call.Command, testInstallSubcmdTerm) {
					// Simulate best-effort terminate failing because app is not running.
					return errors.New("nothing to terminate")
				}

				if slices.Contains(call.Command, testInstallSubcmdInst) {
					_, _ = io.WriteString(stdout, "Installed bundle\n")
				}

				return nil
			},
		}

		var out, errOut bytes.Buffer

		err := runInstallDevice(
			context.Background(),
			fakeClient,
			executor,
			testNamespace,
			testDeviceCLI,
			appDir,
			resolvedInstallOptions{
				signMode:     signModeAuto,
				entitlements: entPath,
				teamID:       testInstallTeamID,
				launch:       true,
			},
			func() string { return "fixed1234567" },
			&out,
			&errOut,
		)
		require.NoError(t, err)
		assert.Empty(t, errOut.String())
		assert.Contains(t, out.String(), "Installed com.example.demo on Device duo-cli")

		calls := executor.Calls()
		require.Len(t, calls, 6)

		wantTarget := processruntime.Target{
			Namespace: testNamespace,
			Pod:       testDeviceCLI + "-pod",
			Container: deviceobj.DeviceRuntimeContainerName,
		}
		for _, call := range calls {
			assert.Equal(t, wantTarget, call.Target)
		}

		// 1. Upload tar into /tmp/rc-install-fixed1234567
		assert.Equal(t, []string{"sh", "-ec", `mkdir -p "$1" && tar -xf - -C "$1"`, "--", "/tmp/rc-install-fixed1234567"}, calls[0].Command)
		require.NotEmpty(t, calls[0].Stdin)

		// Verify uploaded tar stream contains entitlements.plist and excludes ._Demo.
		tr := tar.NewReader(bytes.NewReader(calls[0].Stdin))

		foundEntitlements := false
		for {
			hdr, tarErr := tr.Next()
			if errors.Is(tarErr, io.EOF) {
				break
			}

			require.NoError(t, tarErr)
			assert.NotContains(t, hdr.Name, "._Demo")

			if hdr.Name == "entitlements.plist" {
				foundEntitlements = true
				body, readErr := io.ReadAll(tr)
				require.NoError(t, readErr)

				parsed, parseErr := parseEntitlementsPlist(body)
				require.NoError(t, parseErr)
				assert.Equal(t, testInstallTeamID+"."+testInstallBundleID, parsed[entitlementKeyAppID])
				assert.Equal(t, testInstallTeamID, parsed[entitlementKeyTeamID])
			}
		}

		assert.True(t, foundEntitlements)

		// 2. Sign with rcodesign
		assert.Equal(t, []string{
			x86sim.DefaultRCodesignExecutable,
			"sign",
			"--binary-identifier",
			testInstallBundleID,
			"--entitlements-xml-file",
			"/tmp/rc-install-fixed1234567/entitlements.plist",
			"/tmp/rc-install-fixed1234567/payload/Demo.app/Demo",
		}, calls[1].Command)

		// 3. Best-effort terminate
		assert.Equal(t, []string{
			x86sim.DefaultExecutable,
			testInstallPhoneFlag,
			testInstallSimDevice,
			testInstallSubcmdTerm,
			testInstallBundleID,
		}, calls[2].Command)

		// 4. x86sim install
		assert.Equal(t, []string{
			x86sim.DefaultExecutable,
			testInstallPhoneFlag,
			testInstallSimDevice,
			testInstallSubcmdInst,
			"/tmp/rc-install-fixed1234567/payload/Demo.app",
		}, calls[3].Command)

		// 5. x86sim launch
		assert.Equal(t, []string{
			x86sim.DefaultExecutable,
			testInstallPhoneFlag,
			testInstallSimDevice,
			"launch",
			testInstallBundleID,
		}, calls[4].Command)

		// 6. Cleanup temp dir
		assert.Equal(t, []string{"rm", testInstallRmRecursive, "/tmp/rc-install-fixed1234567"}, calls[5].Command)
	})

	t.Run("CleansUpTempDirEvenWhenInstallFailsAndRespectsNoTerminate", func(t *testing.T) {
		t.Parallel()

		appDir := filepath.Join(t.TempDir(), "Demo.app")
		writeTestAppBundle(t, appDir, testInstallBundleID, "Demo", plist.XMLFormat, buildTestMachO64(t, nil))

		fakeClient := k8stest.NewFakeClient(t, runningX86SimDevice(), runningX86SimPod())
		executor := &fakePodExecutor{
			handler: func(call recordedExecCall, _ io.Writer, _ io.Writer) error {
				if slices.Contains(call.Command, testInstallSubcmdInst) {
					return errors.New("installd rejected bundle")
				}

				return nil
			},
		}

		var out, errOut bytes.Buffer

		err := runInstallDevice(
			context.Background(),
			fakeClient,
			executor,
			testNamespace,
			testDeviceCLI,
			appDir,
			resolvedInstallOptions{
				signMode:    signModeOff,
				noTerminate: true,
			},
			func() string { return "fail99999999" },
			&out,
			&errOut,
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "installd rejected bundle")

		calls := executor.Calls()
		require.Len(t, calls, 3)
		assert.Equal(t, "sh", calls[0].Command[0])
		assert.Equal(t, []string{x86sim.DefaultExecutable, testInstallPhoneFlag, testInstallSimDevice, testInstallSubcmdInst, "/tmp/rc-install-fail99999999/payload/Demo.app"}, calls[1].Command)
		assert.Equal(t, []string{"rm", testInstallRmRecursive, "/tmp/rc-install-fail99999999"}, calls[2].Command)
	})

	t.Run("RemoteURLInstallDirectWithoutUpload", func(t *testing.T) {
		t.Parallel()

		fakeClient := k8stest.NewFakeClient(t, runningX86SimDevice(), runningX86SimPod())
		executor := &fakePodExecutor{}

		var out, errOut bytes.Buffer

		err := runInstallDevice(
			context.Background(),
			fakeClient,
			executor,
			testNamespace,
			testDeviceCLI,
			"https://example.com/releases/Demo.ipa",
			resolvedInstallOptions{
				signMode: signModeOff,
				bundleID: testInstallBundleID,
				launch:   true,
			},
			nil,
			&out,
			&errOut,
		)
		require.NoError(t, err)

		calls := executor.Calls()
		require.Len(t, calls, 3)
		assert.Equal(t, []string{x86sim.DefaultExecutable, testInstallPhoneFlag, testInstallSimDevice, testInstallSubcmdTerm, testInstallBundleID}, calls[0].Command)
		assert.Equal(t, []string{x86sim.DefaultExecutable, testInstallPhoneFlag, testInstallSimDevice, testInstallSubcmdInst, "https://example.com/releases/Demo.ipa"}, calls[1].Command)
		assert.Equal(t, []string{x86sim.DefaultExecutable, testInstallPhoneFlag, testInstallSimDevice, "launch", testInstallBundleID}, calls[2].Command)
	})

	t.Run("RejectsSigningOnRemoteURL", func(t *testing.T) {
		t.Parallel()

		fakeClient := k8stest.NewFakeClient(t, runningX86SimDevice(), runningX86SimPod())
		executor := &fakePodExecutor{}

		var out, errOut bytes.Buffer

		err := runInstallDevice(
			context.Background(),
			fakeClient,
			executor,
			testNamespace,
			testDeviceCLI,
			"https://example.com/releases/Demo.ipa",
			resolvedInstallOptions{
				signMode: signModeAuto,
			},
			nil,
			&out,
			&errOut,
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "requires a local .app bundle")
		assert.Empty(t, executor.Calls())
	})

	t.Run("RejectsLaunchWithoutBundleIDOnURL", func(t *testing.T) {
		t.Parallel()

		fakeClient := k8stest.NewFakeClient(t, runningX86SimDevice(), runningX86SimPod())
		executor := &fakePodExecutor{}

		var out, errOut bytes.Buffer

		err := runInstallDevice(
			context.Background(),
			fakeClient,
			executor,
			testNamespace,
			testDeviceCLI,
			"https://example.com/releases/Demo.ipa",
			resolvedInstallOptions{
				signMode: signModeOff,
				launch:   true,
			},
			nil,
			&out,
			&errOut,
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--launch requires a bundle identifier")
		assert.Empty(t, executor.Calls())
	})

	t.Run("ValidatesDevicePhasePodAndDriver", func(t *testing.T) {
		t.Parallel()

		appDir := filepath.Join(t.TempDir(), "Demo.app")
		writeTestAppBundle(t, appDir, testInstallBundleID, "Demo", plist.XMLFormat, buildTestMachO64(t, nil))

		cases := []struct {
			name    string
			dev     *devicesv1alpha1.Device
			wantErr string
		}{
			{
				name: "NotRunning",
				dev: &devicesv1alpha1.Device{
					ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
						Name:      testDeviceCLI,
						Namespace: testNamespace,
					},
					Status: devicesv1alpha1.DeviceStatus{
						Phase:          devicesv1alpha1.DevicePhaseSuspended,
						DriverKind:     devicedef.DriverKindX86Sim,
						RuntimePodName: testDeviceCLI + "-pod",
					},
				},
				wantErr: "is not running",
			},
			{
				name: "MissingPodName",
				dev: &devicesv1alpha1.Device{
					ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
						Name:      testDeviceCLI,
						Namespace: testNamespace,
					},
					Status: devicesv1alpha1.DeviceStatus{
						Phase:      devicesv1alpha1.DevicePhaseRunning,
						DriverKind: devicedef.DriverKindX86Sim,
					},
				},
				wantErr: "has no running Pod",
			},
			{
				name: "UnsupportedDriver",
				dev: &devicesv1alpha1.Device{
					ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
						Name:      testDeviceCLI,
						Namespace: testNamespace,
					},
					Status: devicesv1alpha1.DeviceStatus{
						Phase:          devicesv1alpha1.DevicePhaseRunning,
						DriverKind:     devicedef.DriverKindAndroid,
						RuntimePodName: testDeviceCLI + "-pod",
					},
				},
				wantErr: "currently supports x86Sim devices only",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				fakeClient := k8stest.NewFakeClient(t, tc.dev)
				executor := &fakePodExecutor{}

				var out, errOut bytes.Buffer

				err := runInstallDevice(
					context.Background(),
					fakeClient,
					executor,
					testNamespace,
					testDeviceCLI,
					appDir,
					resolvedInstallOptions{
						signMode: signModeOff,
					},
					nil,
					&out,
					&errOut,
				)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				assert.Empty(t, executor.Calls())
			})
		}
	})

	t.Run("EmitsMachOConflictWarningToStderrWhileStillSigning", func(t *testing.T) {
		t.Parallel()

		appDir := filepath.Join(t.TempDir(), "Demo.app")
		entXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>application-identifier</key>
	<string>OLDTEAM111.com.example.demo</string>
	<key>com.apple.developer.team-identifier</key>
	<string>OLDTEAM111</string>
</dict>
</plist>`
		writeTestAppBundle(t, appDir, testInstallBundleID, "Demo", plist.XMLFormat, buildTestMachO64(t, []byte(entXML)))

		fakeClient := k8stest.NewFakeClient(t, runningX86SimDevice(), runningX86SimPod())
		executor := &fakePodExecutor{}

		var out, errOut bytes.Buffer

		err := runInstallDevice(
			context.Background(),
			fakeClient,
			executor,
			testNamespace,
			testDeviceCLI,
			appDir,
			resolvedInstallOptions{
				signMode: signModeAuto,
				teamID:   "NEWTEAM222",
			},
			func() string { return "warn12345678" },
			&out,
			&errOut,
		)
		require.NoError(t, err)
		assert.Contains(t, errOut.String(), "Warning:")
		assert.Contains(t, errOut.String(), "swcd")
		assert.Contains(t, errOut.String(), "DEVELOPMENT_TEAM=NEWTEAM222")

		calls := executor.Calls()
		require.Len(t, calls, 5)
		assert.Equal(t, x86sim.DefaultRCodesignExecutable, calls[1].Command[0])
	})

	t.Run("LocalIPAArchiveUploadsAndWarnsWhenSignRequested", func(t *testing.T) {
		t.Parallel()

		ipaPath := filepath.Join(t.TempDir(), "Demo.ipa")
		require.NoError(t, os.WriteFile(ipaPath, []byte("fake-ipa-zip"), 0o600))

		fakeClient := k8stest.NewFakeClient(t, runningX86SimDevice(), runningX86SimPod())
		executor := &fakePodExecutor{}

		var out, errOut bytes.Buffer

		err := runInstallDevice(
			context.Background(),
			fakeClient,
			executor,
			testNamespace,
			testDeviceCLI,
			ipaPath,
			resolvedInstallOptions{
				signMode: signModeAuto,
			},
			func() string { return "ipa123456789" },
			&out,
			&errOut,
		)
		require.NoError(t, err)
		assert.Contains(t, errOut.String(), "assisted signing only inspects unpacked .app bundles")

		calls := executor.Calls()
		require.Len(t, calls, 3)
		assert.Equal(t, []string{x86sim.DefaultExecutable, testInstallPhoneFlag, testInstallSimDevice, testInstallSubcmdInst, "/tmp/rc-install-ipa123456789/payload/Demo.ipa"}, calls[1].Command)
		assert.Equal(t, []string{"rm", testInstallRmRecursive, "/tmp/rc-install-ipa123456789"}, calls[2].Command)
	})
}

func TestPrepareInstallSigningPlan(t *testing.T) {
	t.Parallel()

	sources := map[string]inspectedSource{
		"archive file": {
			Kind:     installSourceArchiveFile,
			BaseName: "Demo.ipa",
		},
		"xcarchive without an app": {
			Kind:     installSourceXCArchive,
			BaseName: "Demo.xcarchive",
		},
	}

	// ROOT CAUSE:
	//
	// Sources without an inspectable .app bundle returned only a warning, also
	// when the caller passed --sign=force, --entitlements, or --team-id. The app
	// was installed without the requested signature and rcctl exited with 0.
	//
	// These options now fail. A plain --sign=auto still only warns.
	rejected := map[string]resolvedInstallOptions{
		"--sign=force": {
			signMode: signModeForce,
		},
		testInstallEntFlag: {
			signMode:     signModeAuto,
			entitlements: testInstallEntPath,
		},
		"--team-id": {
			signMode: signModeAuto,
			teamID:   testInstallTeamID,
		},
	}

	for sourceName, source := range sources {
		for optionName, opts := range rejected {
			t.Run("rejects "+optionName+" for "+sourceName, func(t *testing.T) {
				t.Parallel()

				_, err := prepareInstallSigningPlan(source, opts, testInstallBundleID)
				require.ErrorContains(t, err, "cannot sign "+source.BaseName)
			})
		}

		t.Run("only warns with --sign=auto for "+sourceName, func(t *testing.T) {
			t.Parallel()

			plan, err := prepareInstallSigningPlan(source, resolvedInstallOptions{signMode: signModeAuto}, testInstallBundleID)
			require.NoError(t, err)
			assert.False(t, plan.ShouldSign)
			assert.Len(t, plan.Warnings, 1)
		})
	}
}

func TestResolveInstallBundleID(t *testing.T) {
	t.Parallel()

	local := inspectedSource{
		Bundle: &appBundleInfo{
			BundleIdentifier: testInstallBundleID,
		},
	}

	t.Run("uses CFBundleIdentifier by default", func(t *testing.T) {
		t.Parallel()

		got, err := resolveInstallBundleID(local, "")
		require.NoError(t, err)
		assert.Equal(t, testInstallBundleID, got)
	})

	t.Run("uses --bundle-id when the source cannot be inspected", func(t *testing.T) {
		t.Parallel()

		got, err := resolveInstallBundleID(inspectedSource{}, testInstallBundleID)
		require.NoError(t, err)
		assert.Equal(t, testInstallBundleID, got)
	})

	// ROOT CAUSE:
	//
	// --bundle-id replaced the identifier used to sign, terminate, and launch,
	// but Info.plist kept CFBundleIdentifier. installd registered the app under
	// CFBundleIdentifier, so --launch used an identifier that was not installed.
	//
	// A --bundle-id that differs from CFBundleIdentifier is now rejected.
	t.Run("rejects --bundle-id that differs from CFBundleIdentifier", func(t *testing.T) {
		t.Parallel()

		_, err := resolveInstallBundleID(local, "com.example.other")
		require.ErrorContains(t, err, "does not match CFBundleIdentifier")
	})
}

func TestFetchSimulatorDeviceName(t *testing.T) {
	t.Parallel()

	t.Run("reports a Pod without the device model", func(t *testing.T) {
		t.Parallel()

		pod := runningX86SimPod()
		pod.Spec.Containers[1].Env = nil

		_, err := fetchSimulatorDeviceName(context.Background(), k8stest.NewFakeClient(t, pod), testNamespace, pod.Name)
		require.ErrorContains(t, err, deviceobj.DeviceModelEnv)
	})
}

// failingTarExecutor fails like a remote tar. It exits before it reads stdin,
// unless readStdin is set.
type failingTarExecutor struct {
	readStdin bool
}

func (f failingTarExecutor) Exec(
	_ context.Context,
	_ processruntime.Target,
	_ []string,
	stdin io.Reader,
	_ io.Writer,
	stderr io.Writer,
	_ bool,
) error {
	if f.readStdin {
		_, _ = io.Copy(io.Discard, stdin)
	}

	_, _ = io.WriteString(stderr, "tar: No space left on device")

	return errors.New("command terminated with exit code 2")
}

func TestUploadInstallPayload(t *testing.T) {
	t.Parallel()

	ipaPath := filepath.Join(t.TempDir(), "Demo.ipa")
	require.NoError(t, os.WriteFile(ipaPath, []byte("fake-ipa-zip"), 0o600))

	// ROOT CAUSE:
	//
	// When the remote tar exits early, its error closes the pipe and the local
	// tar writer fails with the same error. The local error was returned first,
	// so the remote stderr was lost.
	//
	// The remote error and its stderr are now reported in that case.
	t.Run("reports remote stderr when the remote tar exits early", func(t *testing.T) {
		t.Parallel()

		err := uploadInstallPayload(context.Background(), failingTarExecutor{}, processruntime.Target{}, "/tmp/stage", ipaPath, "Demo.ipa", nil)
		require.ErrorContains(t, err, "No space left on device")
	})

	t.Run("reports a local pack failure", func(t *testing.T) {
		t.Parallel()

		err := uploadInstallPayload(context.Background(), failingTarExecutor{readStdin: true}, processruntime.Target{}, "/tmp/stage", ipaPath+".missing", "Demo.ipa", nil)
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}
