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
	"bytes"
	"debug/macho"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"howett.net/plist"
)

// buildTestMachO64 synthesizes a minimal valid 64-bit little-endian Mach-O
// executable containing a __TEXT segment and an optional __TEXT,__entitlements
// section so debug/macho parses it cross-platform without external linkers.
func buildTestMachO64(t *testing.T, entitlements []byte) []byte {
	t.Helper()

	const (
		fileHeaderSize = 32
		segment64Size  = 72
		section64Size  = 80
	)

	nsect := uint32(0)
	cmdSize := uint32(segment64Size)
	if len(entitlements) > 0 {
		nsect = 1
		cmdSize += section64Size
	}

	dataOffset := uint32(fileHeaderSize) + cmdSize

	var buf bytes.Buffer

	// mach_header_64 (32 bytes)
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, macho.Magic64))
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(macho.CpuArm64)))
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(0))) // cpusubtype
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(macho.TypeExec)))
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(1))) // ncmds
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, cmdSize))   // sizeofcmds
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(0))) // flags
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(0))) // reserved

	// segment_command_64 (72 bytes)
	var segName [16]byte
	copy(segName[:], "__TEXT")

	fileSize := uint64(dataOffset) + uint64(len(entitlements))

	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(macho.LoadCmdSegment64)))
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, cmdSize))
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, segName))
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint64(0x100000000))) // vmaddr
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, fileSize))            // vmsize
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint64(0)))           // fileoff
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, fileSize))            // filesize
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(5)))           // maxprot
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(5)))           // initprot
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, nsect))               // nsects
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(0)))           // flags

	if len(entitlements) > 0 {
		var sectName [16]byte
		copy(sectName[:], "__entitlements")

		require.NoError(t, binary.Write(&buf, binary.LittleEndian, sectName))
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, segName))
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint64(0x100000000)+uint64(dataOffset))) // addr
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint64(len(entitlements))))              // size
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, dataOffset))                             // offset
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(0)))                              // align
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(0)))                              // reloff
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(0)))                              // nreloc
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(0)))                              // flags
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(0)))                              // reserved1
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(0)))                              // reserved2
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, uint32(0)))                              // reserved3
		_, err := buf.Write(entitlements)
		require.NoError(t, err)
	}

	return buf.Bytes()
}

func buildTestFatMachO(t *testing.T, sliceBytes []byte) []byte {
	t.Helper()

	const (
		fatHeaderSize = 8
		fatArchSize   = 20
		sliceOffset   = uint32(fatHeaderSize + fatArchSize)
	)

	var buf bytes.Buffer

	// Fat headers are big-endian.
	require.NoError(t, binary.Write(&buf, binary.BigEndian, macho.MagicFat))
	require.NoError(t, binary.Write(&buf, binary.BigEndian, uint32(1))) // nfat_arch
	require.NoError(t, binary.Write(&buf, binary.BigEndian, uint32(macho.CpuArm64)))
	require.NoError(t, binary.Write(&buf, binary.BigEndian, uint32(0)))
	require.NoError(t, binary.Write(&buf, binary.BigEndian, sliceOffset))
	require.NoError(t, binary.Write(&buf, binary.BigEndian, uint32(len(sliceBytes))))
	require.NoError(t, binary.Write(&buf, binary.BigEndian, uint32(0)))
	_, err := buf.Write(sliceBytes)
	require.NoError(t, err)

	return buf.Bytes()
}

func writeTestAppBundle(
	t *testing.T,
	appDir string,
	bundleID string,
	executable string,
	plistFormat int,
	execBytes []byte,
) {
	t.Helper()

	require.NoError(t, os.MkdirAll(appDir, 0o755))

	infoData, err := plist.Marshal(infoPlistMetadata{
		BundleIdentifier: bundleID,
		Executable:       executable,
	}, plistFormat)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "Info.plist"), infoData, 0o600))

	if executable != "" && execBytes != nil {
		require.NoError(t, os.WriteFile(filepath.Join(appDir, executable), execBytes, 0o755))
	}
}

func TestInspectAppBundle(t *testing.T) {
	t.Parallel()

	t.Run("XMLInfoPlistAndThinMachOEntitlements", func(t *testing.T) {
		t.Parallel()

		appDir := filepath.Join(t.TempDir(), "Demo.app")
		entXML := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>application-identifier</key>
	<string>OLDTEAM123.com.example.demo</string>
	<key>com.apple.developer.team-identifier</key>
	<string>OLDTEAM123</string>
	<key>com.apple.developer.associated-domains</key>
	<array>
		<string>applinks:example.com</string>
	</array>
</dict>
</plist>`

		machoBytes := buildTestMachO64(t, []byte(entXML))
		writeTestAppBundle(t, appDir, "com.example.demo", "Demo", plist.XMLFormat, machoBytes)

		info, err := inspectAppBundle(appDir)
		require.NoError(t, err)
		assert.Equal(t, "com.example.demo", info.BundleIdentifier)
		assert.Equal(t, "Demo", info.ExecutableName)
		assert.True(t, info.HasEmbeddedEntitlements)
		assert.Equal(t, "OLDTEAM123.com.example.demo", info.EmbeddedAppID)
		assert.Equal(t, "OLDTEAM123", info.EmbeddedTeamID)
		assert.Equal(t, []string{"applinks:example.com"}, info.EmbeddedAssociatedDomains)
	})

	t.Run("BinaryPlistAndUniversalFatMachO", func(t *testing.T) {
		t.Parallel()

		appDir := filepath.Join(t.TempDir(), "FatDemo.app")
		entXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>application-identifier</key>
	<string>FATTEAM999.com.example.fat</string>
</dict>
</plist>`

		thinBytes := buildTestMachO64(t, []byte(entXML))
		fatBytes := buildTestFatMachO(t, thinBytes)
		writeTestAppBundle(t, appDir, "com.example.fat", "FatDemo", plist.BinaryFormat, fatBytes)

		rawPlist, err := os.ReadFile(filepath.Join(appDir, "Info.plist"))
		require.NoError(t, err)
		assert.True(t, bytes.HasPrefix(rawPlist, []byte("bplist00")), "Info.plist must be binary plist")

		info, err := inspectAppBundle(appDir)
		require.NoError(t, err)
		assert.Equal(t, "com.example.fat", info.BundleIdentifier)
		assert.Equal(t, "FatDemo", info.ExecutableName)
		assert.True(t, info.HasEmbeddedEntitlements)
		assert.Equal(t, "FATTEAM999.com.example.fat", info.EmbeddedAppID)
	})

	t.Run("MachOWithoutEmbeddedEntitlements", func(t *testing.T) {
		t.Parallel()

		appDir := filepath.Join(t.TempDir(), "Plain.app")
		machoBytes := buildTestMachO64(t, nil)
		writeTestAppBundle(t, appDir, "com.example.plain", "Plain", plist.XMLFormat, machoBytes)

		info, err := inspectAppBundle(appDir)
		require.NoError(t, err)
		assert.Equal(t, "com.example.plain", info.BundleIdentifier)
		assert.False(t, info.HasEmbeddedEntitlements)
	})
}

func TestResolveSigningPlan(t *testing.T) {
	t.Parallel()

	t.Run("ExplicitEntitlementsWithTeamIDAndPlaceholderExpansion", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		appDir := filepath.Join(tmpDir, "Demo.app")
		writeTestAppBundle(t, appDir, "com.example.demo", "Demo", plist.XMLFormat, buildTestMachO64(t, nil))

		entPath := filepath.Join(tmpDir, "App.entitlements")
		entXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>application-identifier</key>
	<string>$(AppIdentifierPrefix)$(CFBundleIdentifier)</string>
	<key>keychain-access-groups</key>
	<array>
		<string>$(AppIdentifierPrefix)com.example.shared</string>
	</array>
	<key>com.apple.developer.associated-domains</key>
	<array>
		<string>applinks:auth.example.com</string>
	</array>
</dict>
</plist>`
		require.NoError(t, os.WriteFile(entPath, []byte(entXML), 0o600))

		bundle, err := inspectAppBundle(appDir)
		require.NoError(t, err)

		plan, err := resolveSigningPlan(signModeAuto, bundle, bundle.BundleIdentifier, entPath, "NEWTEAM999")
		require.NoError(t, err)
		assert.True(t, plan.ShouldSign)
		assert.Equal(t, entitlementsSourceExplicit, plan.Source)
		assert.Empty(t, plan.Warnings)
		require.NotEmpty(t, plan.EntitlementsXML)

		parsed, err := parseEntitlementsPlist(plan.EntitlementsXML)
		require.NoError(t, err)
		assert.Equal(t, "NEWTEAM999.com.example.demo", parsed[entitlementKeyAppID])
		assert.Equal(t, "NEWTEAM999", parsed[entitlementKeyTeamID])
		assert.Equal(t, []string{"NEWTEAM999.com.example.shared"}, entitlementStringSlice(parsed, entitlementKeyKeychainGroups))
		assert.Equal(t, []string{"applinks:auth.example.com"}, entitlementStringSlice(parsed, entitlementKeyAssociatedDomains))
	})

	t.Run("EmbeddedMachOEntitlementsConflictWarnsAndRewritesTeamID", func(t *testing.T) {
		t.Parallel()

		appDir := filepath.Join(t.TempDir(), "Demo.app")
		entXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>application-identifier</key>
	<string>OLDTEAM111.com.example.demo</string>
	<key>com.apple.developer.team-identifier</key>
	<string>OLDTEAM111</string>
	<key>keychain-access-groups</key>
	<array>
		<string>OLDTEAM111.com.example.demo</string>
	</array>
</dict>
</plist>`
		writeTestAppBundle(t, appDir, "com.example.demo", "Demo", plist.XMLFormat, buildTestMachO64(t, []byte(entXML)))

		bundle, err := inspectAppBundle(appDir)
		require.NoError(t, err)

		plan, err := resolveSigningPlan(signModeAuto, bundle, bundle.BundleIdentifier, "", "NEWTEAM222")
		require.NoError(t, err)
		assert.True(t, plan.ShouldSign)
		assert.Equal(t, entitlementsSourceEmbedded, plan.Source)
		require.Len(t, plan.Warnings, 1)
		assert.Contains(t, plan.Warnings[0], "__TEXT,__entitlements")
		assert.Contains(t, plan.Warnings[0], "swcd")
		assert.Contains(t, plan.Warnings[0], "DEVELOPMENT_TEAM=NEWTEAM222")

		parsed, err := parseEntitlementsPlist(plan.EntitlementsXML)
		require.NoError(t, err)
		assert.Equal(t, "NEWTEAM222.com.example.demo", parsed[entitlementKeyAppID])
		assert.Equal(t, "NEWTEAM222", parsed[entitlementKeyTeamID])
		assert.Equal(t, []string{"NEWTEAM222.com.example.demo"}, entitlementStringSlice(parsed, entitlementKeyKeychainGroups))
	})

	t.Run("DiscoversSiblingSimulatedXcentInDerivedData", func(t *testing.T) {
		t.Parallel()

		derivedData := t.TempDir()
		appDir := filepath.Join(derivedData, "Build", "Products", "Debug-iphonesimulator", "Demo.app")
		writeTestAppBundle(t, appDir, "com.example.demo", "Demo", plist.XMLFormat, buildTestMachO64(t, nil))

		xcentDir := filepath.Join(derivedData, "Build", "Intermediates.noindex", "Demo.build", "Debug-iphonesimulator", "Demo.build")
		require.NoError(t, os.MkdirAll(xcentDir, 0o755))

		xcentPath := filepath.Join(xcentDir, "Demo.app-Simulated.xcent")
		xcentXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>application-identifier</key>
	<string>XCODETEAM1.com.example.demo</string>
	<key>com.apple.developer.associated-domains</key>
	<array>
		<string>applinks:derived.example.com</string>
	</array>
</dict>
</plist>`
		require.NoError(t, os.WriteFile(xcentPath, []byte(xcentXML), 0o600))

		bundle, err := inspectAppBundle(appDir)
		require.NoError(t, err)

		plan, err := resolveSigningPlan(signModeAuto, bundle, bundle.BundleIdentifier, "", "")
		require.NoError(t, err)
		assert.True(t, plan.ShouldSign)
		assert.Equal(t, entitlementsSourceSibling, plan.Source)
		assert.Equal(t, xcentPath, plan.SourcePath)
		assert.Empty(t, plan.Warnings)

		parsed, err := parseEntitlementsPlist(plan.EntitlementsXML)
		require.NoError(t, err)
		assert.Equal(t, "XCODETEAM1.com.example.demo", parsed[entitlementKeyAppID])
		assert.Equal(t, []string{"applinks:derived.example.com"}, entitlementStringSlice(parsed, entitlementKeyAssociatedDomains))
	})

	t.Run("DirectSiblingXcentPreferredOverIntermediates", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		appDir := filepath.Join(tmpDir, "Demo.app")
		writeTestAppBundle(t, appDir, "com.example.demo", "Demo", plist.XMLFormat, buildTestMachO64(t, nil))

		siblingPath := filepath.Join(tmpDir, "Demo.app.xcent")
		xcentXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>application-identifier</key>
	<string>SIBLING001.com.example.demo</string>
</dict>
</plist>`
		require.NoError(t, os.WriteFile(siblingPath, []byte(xcentXML), 0o600))

		bundle, err := inspectAppBundle(appDir)
		require.NoError(t, err)

		plan, err := resolveSigningPlan(signModeAuto, bundle, bundle.BundleIdentifier, "", "TEAM777777")
		require.NoError(t, err)
		assert.True(t, plan.ShouldSign)
		assert.Equal(t, entitlementsSourceSibling, plan.Source)
		assert.Equal(t, siblingPath, plan.SourcePath)

		parsed, err := parseEntitlementsPlist(plan.EntitlementsXML)
		require.NoError(t, err)
		assert.Equal(t, "TEAM777777.com.example.demo", parsed[entitlementKeyAppID])
		assert.Equal(t, "TEAM777777", parsed[entitlementKeyTeamID])
	})

	t.Run("AutoModeWarnsWhenNoEntitlementsFound", func(t *testing.T) {
		t.Parallel()

		appDir := filepath.Join(t.TempDir(), "Plain.app")
		writeTestAppBundle(t, appDir, "com.example.plain", "Plain", plist.XMLFormat, buildTestMachO64(t, nil))

		bundle, err := inspectAppBundle(appDir)
		require.NoError(t, err)

		plan, err := resolveSigningPlan(signModeAuto, bundle, bundle.BundleIdentifier, "", "")
		require.NoError(t, err)
		assert.False(t, plan.ShouldSign)
		assert.Empty(t, plan.EntitlementsXML)
		require.Len(t, plan.Warnings, 1)
		assert.Contains(t, plan.Warnings[0], "no entitlements found")
	})

	t.Run("ForceModeStillSignsWhenNoEntitlementsFound", func(t *testing.T) {
		t.Parallel()

		appDir := filepath.Join(t.TempDir(), "Plain.app")
		writeTestAppBundle(t, appDir, "com.example.plain", "Plain", plist.XMLFormat, buildTestMachO64(t, nil))

		bundle, err := inspectAppBundle(appDir)
		require.NoError(t, err)

		plan, err := resolveSigningPlan(signModeForce, bundle, bundle.BundleIdentifier, "", "")
		require.NoError(t, err)
		assert.True(t, plan.ShouldSign)
		assert.Empty(t, plan.EntitlementsXML)
		require.Len(t, plan.Warnings, 1)
		assert.Contains(t, plan.Warnings[0], "no entitlements found")
	})

	t.Run("SynthesizesEntitlementsWhenTeamIDProvidedWithoutExistingEntitlements", func(t *testing.T) {
		t.Parallel()

		appDir := filepath.Join(t.TempDir(), "Plain.app")
		writeTestAppBundle(t, appDir, "com.example.plain", "Plain", plist.XMLFormat, buildTestMachO64(t, nil))

		bundle, err := inspectAppBundle(appDir)
		require.NoError(t, err)

		plan, err := resolveSigningPlan(signModeAuto, bundle, bundle.BundleIdentifier, "", "SYNTH12345")
		require.NoError(t, err)
		assert.True(t, plan.ShouldSign)
		assert.Equal(t, entitlementsSourceSynthesized, plan.Source)

		parsed, err := parseEntitlementsPlist(plan.EntitlementsXML)
		require.NoError(t, err)
		assert.Equal(t, "SYNTH12345.com.example.plain", parsed[entitlementKeyAppID])
		assert.Equal(t, "SYNTH12345", parsed[entitlementKeyTeamID])
	})
}
