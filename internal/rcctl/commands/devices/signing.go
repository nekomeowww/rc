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
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"howett.net/plist"
)

type signMode string

const (
	signModeOff   signMode = "off"
	signModeAuto  signMode = "auto"
	signModeForce signMode = "force"

	entitlementKeyAppID             = "application-identifier"
	entitlementKeyLegacyAppID       = "com.apple.application-identifier"
	entitlementKeyTeamID            = "com.apple.developer.team-identifier"
	entitlementKeyAssociatedDomains = "com.apple.developer.associated-domains"
	entitlementKeyKeychainGroups    = "keychain-access-groups"
)

type entitlementsSource string

const (
	entitlementsSourceNone        entitlementsSource = ""
	entitlementsSourceExplicit    entitlementsSource = "explicit"
	entitlementsSourceEmbedded    entitlementsSource = "embedded"
	entitlementsSourceSibling     entitlementsSource = "sibling"
	entitlementsSourceSynthesized entitlementsSource = "synthesized"
)

type infoPlistMetadata struct {
	BundleIdentifier string `plist:"CFBundleIdentifier"`
	Executable       string `plist:"CFBundleExecutable"`
}

// appBundleInfo describes metadata inspected from a local .app bundle.
type appBundleInfo struct {
	AppDir                    string
	BundleIdentifier          string
	ExecutableName            string
	ExecutablePath            string
	HasEmbeddedEntitlements   bool
	EmbeddedEntitlements      map[string]any
	EmbeddedAppID             string
	EmbeddedTeamID            string
	EmbeddedAssociatedDomains []string
}

// signingPlan captures the resolved in-Pod signing actions and user-facing
// diagnostics for a local app bundle.
type signingPlan struct {
	ShouldSign      bool
	BundleID        string
	EntitlementsXML []byte
	Source          entitlementsSource
	SourcePath      string
	Warnings        []string
}

func parseSignMode(raw string) (signMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(signModeOff):
		return signModeOff, nil
	case string(signModeAuto):
		return signModeAuto, nil
	case string(signModeForce):
		return signModeForce, nil
	default:
		return "", fmt.Errorf("invalid --sign mode %q (expected off, auto, or force)", raw)
	}
}

func validateTeamID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("--team-id must not be empty")
	}

	for _, ch := range trimmed {
		isAlnum := (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
		if !isAlnum {
			return "", fmt.Errorf("invalid --team-id %q (expected alphanumeric Apple Team ID)", raw)
		}
	}

	return trimmed, nil
}

// inspectAppBundle reads Info.plist (XML or binary plist) and inspects the main
// Mach-O binary's __TEXT,__entitlements section when present.
func inspectAppBundle(appDir string) (*appBundleInfo, error) {
	infoPlistPath := filepath.Join(appDir, "Info.plist")

	rawInfo, err := os.ReadFile(infoPlistPath)
	if err != nil {
		return nil, fmt.Errorf("read Info.plist %q: %w", infoPlistPath, err)
	}

	var meta infoPlistMetadata

	_, err = plist.Unmarshal(rawInfo, &meta)
	if err != nil {
		return nil, fmt.Errorf("parse Info.plist %q: %w", infoPlistPath, err)
	}

	info := &appBundleInfo{
		AppDir:           appDir,
		BundleIdentifier: strings.TrimSpace(meta.BundleIdentifier),
		ExecutableName:   strings.TrimSpace(meta.Executable),
	}

	if info.ExecutableName == "" {
		return info, nil
	}

	info.ExecutablePath = filepath.Join(appDir, info.ExecutableName)
	populateEmbeddedEntitlements(info)

	return info, nil
}

func populateEmbeddedEntitlements(info *appBundleInfo) {
	embeddedRaw, readErr := readMachOEmbeddedEntitlements(info.ExecutablePath)
	if readErr != nil || len(embeddedRaw) == 0 {
		return
	}

	embeddedMap, parseErr := parseEntitlementsPlist(embeddedRaw)
	if parseErr != nil {
		return
	}

	info.HasEmbeddedEntitlements = true
	info.EmbeddedEntitlements = embeddedMap
	info.EmbeddedAppID = entitlementAppID(embeddedMap)
	info.EmbeddedTeamID = entitlementString(embeddedMap, entitlementKeyTeamID)
	info.EmbeddedAssociatedDomains = entitlementStringSlice(embeddedMap, entitlementKeyAssociatedDomains)
}

// readMachOEmbeddedEntitlements extracts the __TEXT,__entitlements section from
// either a thin or universal (fat) Mach-O binary.
func readMachOEmbeddedEntitlements(execPath string) ([]byte, error) {
	fatFile, fatErr := macho.OpenFat(execPath)
	if fatErr == nil {
		defer func() { _ = fatFile.Close() }()

		for _, arch := range fatFile.Arches {
			data, err := readMachOFileEntitlements(arch.File)
			if err != nil {
				return nil, err
			}

			if len(data) > 0 {
				return data, nil
			}
		}

		return nil, nil
	}

	if !errors.Is(fatErr, macho.ErrNotFat) {
		return nil, fmt.Errorf("open Mach-O %q: %w", execPath, fatErr)
	}

	machoFile, err := macho.Open(execPath)
	if err != nil {
		return nil, fmt.Errorf("open Mach-O %q: %w", execPath, err)
	}

	defer func() { _ = machoFile.Close() }()

	return readMachOFileEntitlements(machoFile)
}

func readMachOFileEntitlements(machoFile *macho.File) ([]byte, error) {
	var sec *macho.Section
	for _, candidate := range machoFile.Sections {
		if candidate.Seg == "__TEXT" && candidate.Name == "__entitlements" {
			sec = candidate

			break
		}
	}

	if sec == nil {
		return nil, nil
	}

	data, err := sec.Data()
	if err != nil {
		return nil, fmt.Errorf("read __TEXT,__entitlements section: %w", err)
	}

	trimmed := bytes.TrimSpace(bytes.TrimRight(data, "\x00"))
	if len(trimmed) == 0 {
		return nil, nil
	}

	return trimmed, nil
}

func parseEntitlementsPlist(raw []byte) (map[string]any, error) {
	var parsed map[string]any

	_, err := plist.Unmarshal(raw, &parsed)
	if err != nil {
		return nil, fmt.Errorf("parse entitlements plist: %w", err)
	}

	if parsed == nil {
		parsed = make(map[string]any)
	}

	return parsed, nil
}

func resolveSigningPlan(
	mode signMode,
	bundle *appBundleInfo,
	bundleID string,
	explicitEntitlementsPath string,
	teamID string,
) (signingPlan, error) {
	if mode == signModeOff {
		return signingPlan{
			BundleID: bundleID,
		}, nil
	}

	if bundle == nil {
		return signingPlan{
			BundleID: bundleID,
		}, nil
	}

	if bundle.ExecutableName == "" {
		return signingPlan{}, fmt.Errorf("cannot sign %q: Info.plist is missing CFBundleExecutable", bundle.AppDir)
	}

	_, statErr := os.Stat(bundle.ExecutablePath)
	if statErr != nil {
		return signingPlan{}, fmt.Errorf("cannot sign %q: main executable %q is not accessible: %w", bundle.AppDir, bundle.ExecutablePath, statErr)
	}

	resolvedMap, source, sourcePath, err := resolveEntitlementsMap(bundle, bundleID, explicitEntitlementsPath, teamID)
	if err != nil {
		return signingPlan{}, err
	}

	plan := signingPlan{
		BundleID:   bundleID,
		Source:     source,
		SourcePath: sourcePath,
	}

	if resolvedMap == nil {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf(
			"no entitlements found for %s (checked --entitlements, Mach-O __TEXT,__entitlements, and sibling *.xcent); "+
				"Associated Domains and HTTPS OAuth callbacks may fail without entitlements",
			filepath.Base(bundle.AppDir),
		))

		if mode == signModeForce {
			plan.ShouldSign = true
		}

		return plan, nil
	}

	rewriteEntitlements(resolvedMap, teamID, bundleID)

	if warning := detectEmbeddedEntitlementsConflict(bundle, resolvedMap, source, teamID); warning != "" {
		plan.Warnings = append(plan.Warnings, warning)
	}

	xmlBytes, err := marshalEntitlementsXML(resolvedMap)
	if err != nil {
		return signingPlan{}, err
	}

	plan.ShouldSign = true
	plan.EntitlementsXML = xmlBytes

	return plan, nil
}

func resolveEntitlementsMap(
	bundle *appBundleInfo,
	bundleID string,
	explicitPath string,
	teamID string,
) (map[string]any, entitlementsSource, string, error) {
	if trimmed := strings.TrimSpace(explicitPath); trimmed != "" {
		raw, err := os.ReadFile(trimmed)
		if err != nil {
			return nil, entitlementsSourceNone, "", fmt.Errorf("read --entitlements file %q: %w", trimmed, err)
		}

		parsed, err := parseEntitlementsPlist(raw)
		if err != nil {
			return nil, entitlementsSourceNone, "", fmt.Errorf("parse --entitlements file %q: %w", trimmed, err)
		}

		return parsed, entitlementsSourceExplicit, trimmed, nil
	}

	if bundle.HasEmbeddedEntitlements {
		return cloneEntitlementsMap(bundle.EmbeddedEntitlements), entitlementsSourceEmbedded, bundle.ExecutablePath, nil
	}

	if siblingPath := discoverSiblingXcent(bundle.AppDir); siblingPath != "" {
		raw, err := os.ReadFile(siblingPath)
		if err != nil {
			return nil, entitlementsSourceNone, "", fmt.Errorf("read discovered entitlements %q: %w", siblingPath, err)
		}

		parsed, err := parseEntitlementsPlist(raw)
		if err != nil {
			return nil, entitlementsSourceNone, "", fmt.Errorf("parse discovered entitlements %q: %w", siblingPath, err)
		}

		return parsed, entitlementsSourceSibling, siblingPath, nil
	}

	if teamID != "" {
		if bundleID == "" {
			return nil, entitlementsSourceNone, "", errors.New("--team-id requires a bundle identifier (Info.plist CFBundleIdentifier or --bundle-id)")
		}

		return map[string]any{
			entitlementKeyAppID:  teamID + "." + bundleID,
			entitlementKeyTeamID: teamID,
		}, entitlementsSourceSynthesized, "", nil
	}

	return nil, entitlementsSourceNone, "", nil
}

// discoverSiblingXcent checks Xcode build outputs alongside the .app bundle
// and in Xcode's DerivedData Intermediates.noindex tree for *.app-Simulated.xcent
// or *.app.xcent files.
func discoverSiblingXcent(appDir string) string {
	cleanDir := filepath.Clean(appDir)
	parentDir := filepath.Dir(cleanDir)
	appBase := filepath.Base(cleanDir)
	appStem := strings.TrimSuffix(appBase, filepath.Ext(appBase))

	directCandidates := []string{
		filepath.Join(parentDir, appBase+"-Simulated.xcent"),
		filepath.Join(parentDir, appBase+".xcent"),
		filepath.Join(parentDir, appStem+"-Simulated.xcent"),
		filepath.Join(parentDir, appStem+".xcent"),
	}
	for _, candidate := range directCandidates {
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return candidate
		}
	}

	// Xcode DerivedData layout:
	//   .../Build/Products/<Config>-iphonesimulator/<App>.app
	//   .../Build/Intermediates.noindex/<Project>.build/<Config>-iphonesimulator/<Target>.build/<App>.app-Simulated.xcent
	productsDir := filepath.Dir(parentDir)
	if filepath.Base(productsDir) != "Products" {
		return ""
	}

	configName := filepath.Base(parentDir)
	buildDir := filepath.Dir(productsDir)

	globPatterns := []string{
		filepath.Join(buildDir, "Intermediates.noindex", "*.build", configName, "*.build", appBase+"-Simulated.xcent"),
		filepath.Join(buildDir, "Intermediates.noindex", "*.build", configName, "*.build", appBase+".xcent"),
	}
	for _, pattern := range globPatterns {
		matches, err := filepath.Glob(pattern)
		if err != nil || len(matches) == 0 {
			continue
		}

		slices.Sort(matches)

		for _, match := range matches {
			info, statErr := os.Stat(match)
			if statErr == nil && !info.IsDir() {
				return match
			}
		}
	}

	return ""
}

func rewriteEntitlements(entitlements map[string]any, teamID, bundleID string) {
	oldTeamID := entitlementString(entitlements, entitlementKeyTeamID)
	if oldTeamID == "" {
		if existingAppID := entitlementAppID(entitlements); existingAppID != "" {
			if prefix, _, found := strings.Cut(existingAppID, "."); found && !strings.Contains(prefix, "$(") {
				oldTeamID = prefix
			}
		}
	}

	effectiveTeamID := teamID
	if effectiveTeamID == "" {
		effectiveTeamID = oldTeamID
	}

	expandPlaceholdersInMap(entitlements, effectiveTeamID, bundleID)

	if teamID == "" {
		return
	}

	entitlements[entitlementKeyTeamID] = teamID

	if bundleID != "" {
		entitlements[entitlementKeyAppID] = teamID + "." + bundleID
	} else if existingAppID := entitlementAppID(entitlements); existingAppID != "" {
		if _, suffix, found := strings.Cut(existingAppID, "."); found && suffix != "" {
			entitlements[entitlementKeyAppID] = teamID + "." + suffix
		}
	}

	if _, hasLegacy := entitlements[entitlementKeyLegacyAppID]; hasLegacy {
		if updatedAppID := entitlementString(entitlements, entitlementKeyAppID); updatedAppID != "" {
			entitlements[entitlementKeyLegacyAppID] = updatedAppID
		}
	}

	if oldTeamID != "" && oldTeamID != teamID {
		rewriteTeamPrefixInSlice(entitlements, entitlementKeyKeychainGroups, oldTeamID, teamID)
	}
}

func expandPlaceholdersInMap(target map[string]any, teamID, bundleID string) {
	for key, val := range target {
		target[key] = expandPlaceholdersInValue(val, teamID, bundleID)
	}
}

func expandPlaceholdersInValue(val any, teamID, bundleID string) any {
	switch typed := val.(type) {
	case string:
		updated := typed
		if teamID != "" {
			updated = strings.ReplaceAll(updated, "$(AppIdentifierPrefix)", teamID+".")
		}

		if bundleID != "" {
			updated = strings.ReplaceAll(updated, "$(CFBundleIdentifier)", bundleID)
		}

		return updated
	case []any:
		out := make([]any, len(typed))
		for idx, item := range typed {
			out[idx] = expandPlaceholdersInValue(item, teamID, bundleID)
		}

		return out
	case []string:
		out := make([]any, len(typed))
		for idx, item := range typed {
			out[idx] = expandPlaceholdersInValue(item, teamID, bundleID)
		}

		return out
	case map[string]any:
		cloned := make(map[string]any, len(typed))
		for k, v := range typed {
			cloned[k] = expandPlaceholdersInValue(v, teamID, bundleID)
		}

		return cloned
	default:
		return val
	}
}

func rewriteTeamPrefixInSlice(entitlements map[string]any, key, oldTeamID, newTeamID string) {
	raw, exists := entitlements[key]
	if !exists {
		return
	}

	items, ok := raw.([]any)
	if !ok {
		return
	}

	oldPrefix := oldTeamID + "."
	newPrefix := newTeamID + "."

	for idx, item := range items {
		strVal, isStr := item.(string)
		if !isStr {
			continue
		}

		if rest, found := strings.CutPrefix(strVal, oldPrefix); found {
			items[idx] = newPrefix + rest
		}
	}
}

func detectEmbeddedEntitlementsConflict(
	bundle *appBundleInfo,
	resolved map[string]any,
	source entitlementsSource,
	requestedTeamID string,
) string {
	if bundle == nil || !bundle.HasEmbeddedEntitlements {
		return ""
	}

	resolvedAppID := entitlementAppID(resolved)
	resolvedTeamID := entitlementString(resolved, entitlementKeyTeamID)
	resolvedDomains := entitlementStringSlice(resolved, entitlementKeyAssociatedDomains)

	appIDMismatch := bundle.EmbeddedAppID != "" && resolvedAppID != "" && bundle.EmbeddedAppID != resolvedAppID
	teamIDMismatch := bundle.EmbeddedTeamID != "" && resolvedTeamID != "" && bundle.EmbeddedTeamID != resolvedTeamID
	domainsMismatch := source == entitlementsSourceExplicit &&
		(len(bundle.EmbeddedAssociatedDomains) > 0 || len(resolvedDomains) > 0) &&
		!slices.Equal(bundle.EmbeddedAssociatedDomains, resolvedDomains)

	if !appIDMismatch && !teamIDMismatch && !domainsMismatch {
		return ""
	}

	adviceTeam := requestedTeamID
	if adviceTeam == "" {
		adviceTeam = resolvedTeamID
	}

	if adviceTeam == "" {
		adviceTeam = "<TEAM_ID>"
	}

	details := make([]string, 0, 3)
	if appIDMismatch {
		details = append(details, fmt.Sprintf("application-identifier embedded=%q requested=%q", bundle.EmbeddedAppID, resolvedAppID))
	}

	if teamIDMismatch && !appIDMismatch {
		details = append(details, fmt.Sprintf("team-identifier embedded=%q requested=%q", bundle.EmbeddedTeamID, resolvedTeamID))
	}

	if domainsMismatch {
		details = append(details, "com.apple.developer.associated-domains differs from embedded Mach-O entitlements")
	}

	return fmt.Sprintf(
		"Mach-O %s already embeds __TEXT,__entitlements (%s); "+
			"iOS Simulator's swcd reads __TEXT,__entitlements before LC_CODE_SIGNATURE, so in-Pod rcodesign cannot override it for Associated Domains. "+
			"Rebuild with DEVELOPMENT_TEAM=%s (or strip/relink __TEXT,__entitlements) to update embedded entitlements",
		bundle.ExecutableName,
		strings.Join(details, "; "),
		adviceTeam,
	)
}

func marshalEntitlementsXML(entitlements map[string]any) ([]byte, error) {
	data, err := plist.MarshalIndent(entitlements, plist.XMLFormat, "\t")
	if err != nil {
		return nil, fmt.Errorf("encode entitlements XML plist: %w", err)
	}

	return data, nil
}

func cloneEntitlementsMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}

	dst := make(map[string]any, len(src))
	maps.Copy(dst, src)

	for key, val := range dst {
		switch typed := val.(type) {
		case []any:
			dst[key] = slices.Clone(typed)
		case map[string]any:
			dst[key] = cloneEntitlementsMap(typed)
		}
	}

	return dst
}

func entitlementAppID(entitlements map[string]any) string {
	if appID := entitlementString(entitlements, entitlementKeyAppID); appID != "" {
		return appID
	}

	return entitlementString(entitlements, entitlementKeyLegacyAppID)
}

func entitlementString(entitlements map[string]any, key string) string {
	val, exists := entitlements[key]
	if !exists {
		return ""
	}

	strVal, ok := val.(string)
	if !ok {
		return ""
	}

	return strings.TrimSpace(strVal)
}

func entitlementStringSlice(entitlements map[string]any, key string) []string {
	val, exists := entitlements[key]
	if !exists {
		return nil
	}

	switch typed := val.(type) {
	case []string:
		return slices.Clone(typed)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if strVal, ok := item.(string); ok {
				out = append(out, strVal)
			}
		}

		return out
	default:
		return nil
	}
}
