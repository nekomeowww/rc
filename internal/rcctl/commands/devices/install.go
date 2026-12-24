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
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/k8s/podexec"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/x86sim"
)

const (
	defaultInstallCleanupTimeout = 15 * time.Second
	stagedPayloadSubdir          = "payload"
	stagedEntitlementsFilename   = "entitlements.plist"
)

type installOptions struct {
	sign         string
	signChanged  bool
	entitlements string
	teamID       string
	bundleID     string
	launch       bool
	noTerminate  bool
}

type resolvedInstallOptions struct {
	signMode     signMode
	entitlements string
	teamID       string
	bundleID     string
	launch       bool
	noTerminate  bool
}

// requiresSigning reports whether the caller asked for a signature that must not
// be skipped. A plain --sign=auto may be skipped with a warning.
func (o resolvedInstallOptions) requiresSigning() bool {
	return o.signMode == signModeForce || o.entitlements != "" || o.teamID != ""
}

type installSourceKind int

const (
	installSourceURL installSourceKind = iota + 1
	installSourceAppBundle
	installSourceXCArchive
	installSourceArchiveFile
)

type inspectedSource struct {
	Kind           installSourceKind
	Raw            string
	LocalPath      string
	BaseName       string
	Bundle         *appBundleInfo
	RelExecInStage string
}

func newInstallCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var opts installOptions

	cmd := &cobra.Command{
		Use:   "install NAME SOURCE",
		Short: "Install a local app bundle, archive, or HTTP(S) URL onto a running Device",
		Long: `Install an iOS app onto a running x86Sim Device.

SOURCE may be a local path (.app directory, .ipa, .xcarchive, .zip, .tar.gz, .tgz, .tar)
or an http:// / https:// URL.

Local uploads stream via tar into the Device Pod while automatically filtering macOS
AppleDouble (._*) and .DS_Store files that break iOS installd.

Pass -s (or --sign=auto / --sign=force) to resolve entitlements and ad-hoc sign the
staged executable in-Pod with rcodesign before installing.`,
		Example: `  # Install a local simulator .app bundle
  rcctl devices install ios-dev ./build/MyApp.app

  # Install with assisted signing and launch immediately
  rcctl devices install ios-dev -s ./build/MyApp.app --launch

  # Inject a Team ID and explicit entitlements plist
  rcctl devices install ios-dev ./build/MyApp.app --entitlements ./App.entitlements --team-id ABCDE12345

  # Install directly from an HTTP(S) URL
  rcctl devices install ios-dev https://example.com/MyApp.ipa`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.signChanged = cmd.Flags().Changed("sign")

			resolvedOpts, err := resolveInstallOptions(opts)
			if err != nil {
				return err
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			podExecutor, err := podexec.NewKubernetesPodExecutor(clusterClient.Config)
			if err != nil {
				return err
			}

			return runInstallDevice(
				cmd.Context(),
				clusterClient.Kube,
				podExecutor,
				namespace,
				args[0],
				args[1],
				resolvedOpts,
				newInstallStageID,
				cmd.OutOrStdout(),
				cmd.ErrOrStderr(),
			)
		},
	}

	cmd.Flags().StringVarP(
		&opts.sign,
		"sign",
		"s",
		string(signModeOff),
		"Assisted in-Pod rcodesign mode (off, auto, force); bare -s defaults to auto",
	)
	cmd.Flags().Lookup("sign").NoOptDefVal = string(signModeAuto)

	cmd.Flags().StringVar(&opts.entitlements, "entitlements", "", "Explicit entitlements XML plist file (implies --sign=auto unless --sign=off)")
	cmd.Flags().StringVar(&opts.teamID, "team-id", "", "Apple Team ID to inject into application-identifier and com.apple.developer.team-identifier (implies --sign=auto unless --sign=off)")
	cmd.Flags().StringVar(&opts.bundleID, "bundle-id", "", "App bundle identifier for --launch when SOURCE is a URL or archive (defaults to CFBundleIdentifier from Info.plist)")
	cmd.Flags().BoolVar(&opts.launch, "launch", false, "Launch the installed app after installation")
	cmd.Flags().BoolVar(&opts.noTerminate, "no-terminate", false, "Skip terminating an existing running instance before reinstalling")

	return cmd
}

func resolveInstallOptions(opts installOptions) (resolvedInstallOptions, error) {
	mode, err := parseSignMode(opts.sign)
	if err != nil {
		return resolvedInstallOptions{}, err
	}

	entitlementsPath := strings.TrimSpace(opts.entitlements)

	teamID := ""
	if strings.TrimSpace(opts.teamID) != "" {
		teamID, err = validateTeamID(opts.teamID)
		if err != nil {
			return resolvedInstallOptions{}, err
		}
	}

	if !opts.signChanged && (entitlementsPath != "" || teamID != "") {
		mode = signModeAuto
	}

	return resolvedInstallOptions{
		signMode:     mode,
		entitlements: entitlementsPath,
		teamID:       teamID,
		bundleID:     strings.TrimSpace(opts.bundleID),
		launch:       opts.launch,
		noTerminate:  opts.noTerminate,
	}, nil
}

func runInstallDevice(
	ctx context.Context,
	kube client.Client,
	execRunner podexec.PodExecutor,
	namespace string,
	deviceName string,
	rawSource string,
	opts resolvedInstallOptions,
	stageIDFn func() string,
	out io.Writer,
	errOut io.Writer,
) error {
	source, err := inspectInstallSource(rawSource)
	if err != nil {
		return err
	}

	bundleID, err := resolveInstallBundleID(source, opts.bundleID)
	if err != nil {
		return err
	}

	plan, err := prepareInstallSigningPlan(source, opts, bundleID)
	if err != nil {
		return err
	}

	if opts.launch && bundleID == "" {
		return errors.New("--launch requires a bundle identifier; pass --bundle-id when installing from a URL or archive")
	}

	for _, warning := range plan.Warnings {
		_, _ = fmt.Fprintf(errOut, "Warning: %s\n", warning)
	}

	dev, err := fetchInstallTargetDevice(ctx, kube, namespace, deviceName)
	if err != nil {
		return err
	}

	execTarget := processruntime.Target{
		Namespace: namespace,
		Pod:       dev.Status.RuntimePodName,
		Container: deviceobj.DeviceRuntimeContainerName,
	}

	simDevice, err := fetchSimulatorDeviceName(ctx, kube, namespace, dev.Status.RuntimePodName)
	if err != nil {
		return err
	}

	x86CLI := x86sim.NewCLI(x86sim.WithCLIPhone(simDevice))

	if source.Kind == installSourceURL {
		return runRemoteURLInstall(ctx, execRunner, execTarget, x86CLI, deviceName, source.Raw, bundleID, opts, out, errOut)
	}

	return runLocalInstall(ctx, execRunner, execTarget, x86CLI, deviceName, source, bundleID, opts, plan, stageIDFn, out, errOut)
}

// resolveInstallBundleID returns the identifier under which installd registers
// the app. It rejects an override that differs from Info.plist, because rcctl
// does not rewrite Info.plist.
func resolveInstallBundleID(source inspectedSource, override string) (string, error) {
	if source.Bundle == nil {
		return override, nil
	}

	actual := source.Bundle.BundleIdentifier
	if override != "" && override != actual {
		return "", fmt.Errorf("--bundle-id %q does not match CFBundleIdentifier %q in Info.plist", override, actual)
	}

	return actual, nil
}

func prepareInstallSigningPlan(source inspectedSource, opts resolvedInstallOptions, bundleID string) (signingPlan, error) {
	if opts.signMode == signModeOff {
		return signingPlan{
			BundleID: bundleID,
		}, nil
	}

	switch source.Kind {
	case installSourceURL:
		return signingPlan{}, errors.New("assisted signing (--sign, --entitlements, --team-id) requires a local .app bundle, not a remote URL")
	case installSourceArchiveFile:
		if opts.requiresSigning() {
			return signingPlan{}, fmt.Errorf("cannot sign %s: --sign=force, --entitlements, and --team-id require an unpacked .app bundle", source.BaseName)
		}

		return signingPlan{
			BundleID: bundleID,
			Warnings: []string{
				"assisted signing only inspects unpacked .app bundles; skipping rcodesign for archive " + source.BaseName,
			},
		}, nil
	case installSourceAppBundle, installSourceXCArchive:
		if source.Bundle == nil {
			if opts.requiresSigning() {
				return signingPlan{}, fmt.Errorf("cannot sign %s: no single readable .app bundle found inside", source.BaseName)
			}

			return signingPlan{
				BundleID: bundleID,
				Warnings: []string{
					fmt.Sprintf("no .app bundle found inside %s; skipping rcodesign", source.BaseName),
				},
			}, nil
		}

		return resolveSigningPlan(opts.signMode, source.Bundle, bundleID, opts.entitlements, opts.teamID)
	default:
		return signingPlan{
			BundleID: bundleID,
		}, nil
	}
}

func fetchInstallTargetDevice(
	ctx context.Context,
	kube client.Client,
	namespace string,
	deviceName string,
) (*devicesv1alpha1.Device, error) {
	var dev devicesv1alpha1.Device

	err := kube.Get(ctx, client.ObjectKey{Namespace: namespace, Name: deviceName}, &dev)
	if err != nil {
		return nil, fmt.Errorf("get Device %q: %w", deviceName, err)
	}

	if dev.Status.Phase != devicesv1alpha1.DevicePhaseRunning {
		return nil, fmt.Errorf("device %q is not running (phase=%s)", deviceName, dev.Status.Phase)
	}

	if dev.Status.RuntimePodName == "" {
		return nil, fmt.Errorf("device %q has no running Pod (phase=%s)", deviceName, dev.Status.Phase)
	}

	if dev.Status.DriverKind != devicedef.DriverKindX86Sim {
		return nil, fmt.Errorf("device %q uses driver %q; rcctl devices install currently supports %s devices only", deviceName, dev.Status.DriverKind, devicedef.DriverKindX86Sim)
	}

	return &dev, nil
}

// fetchSimulatorDeviceName returns the x86sim device that rc-kube booted in the
// runtime Pod. Without it, x86sim uses its default device directory, which
// rc-kube does not create.
//
// The name comes from the Pod, because Device.status.model does not include the
// model override of the x86sim driver.
func fetchSimulatorDeviceName(ctx context.Context, kube client.Client, namespace, podName string) (string, error) {
	var pod corev1.Pod

	err := kube.Get(ctx, client.ObjectKey{Namespace: namespace, Name: podName}, &pod)
	if err != nil {
		return "", fmt.Errorf("get Device Pod %q: %w", podName, err)
	}

	for _, container := range pod.Spec.Containers {
		if container.Name != deviceobj.DeviceRuntimeContainerName {
			continue
		}

		for _, env := range container.Env {
			if env.Name == deviceobj.DeviceModelEnv {
				return x86sim.DeviceDirName(env.Value), nil
			}
		}
	}

	return "", fmt.Errorf("device Pod %q has no %s in container %q", podName, deviceobj.DeviceModelEnv, deviceobj.DeviceRuntimeContainerName)
}

func runRemoteURLInstall(
	ctx context.Context,
	execRunner podexec.PodExecutor,
	execTarget processruntime.Target,
	x86CLI *x86sim.CLI,
	deviceName string,
	rawURL string,
	bundleID string,
	opts resolvedInstallOptions,
	out io.Writer,
	errOut io.Writer,
) error {
	if !opts.noTerminate && bundleID != "" {
		terminateBestEffort(ctx, execRunner, execTarget, x86CLI, bundleID)
	}

	err := execRunner.Exec(ctx, execTarget, x86CLI.BuildInstallCommand(rawURL).Args(), nil, out, errOut, false)
	if err != nil {
		return fmt.Errorf("install %q on Device %q: %w", rawURL, deviceName, err)
	}

	if opts.launch && bundleID != "" {
		err = execRunner.Exec(ctx, execTarget, x86CLI.BuildLaunchCommand(bundleID).Args(), nil, out, errOut, false)
		if err != nil {
			return fmt.Errorf("launch %q on Device %q: %w", bundleID, deviceName, err)
		}
	}

	writeInstallSummary(out, deviceName, bundleID, rawURL)

	return nil
}

func runLocalInstall(
	ctx context.Context,
	execRunner podexec.PodExecutor,
	execTarget processruntime.Target,
	x86CLI *x86sim.CLI,
	deviceName string,
	source inspectedSource,
	bundleID string,
	opts resolvedInstallOptions,
	plan signingPlan,
	stageIDFn func() string,
	out io.Writer,
	errOut io.Writer,
) error {
	if stageIDFn == nil {
		stageIDFn = newInstallStageID
	}

	stageDir := path.Join("/tmp", "rc-install-"+stageIDFn())

	defer cleanupStageDir(ctx, execRunner, execTarget, stageDir)

	err := uploadInstallPayload(ctx, execRunner, execTarget, stageDir, source.LocalPath, source.BaseName, plan.EntitlementsXML)
	if err != nil {
		return fmt.Errorf("upload %q to Device %q: %w", source.Raw, deviceName, err)
	}

	stagedTarget := path.Join(stageDir, stagedPayloadSubdir, source.BaseName)

	if plan.ShouldSign {
		stagedExec := path.Join(stagedTarget, source.RelExecInStage)

		entitlementsPathInPod := ""
		if len(plan.EntitlementsXML) > 0 {
			entitlementsPathInPod = path.Join(stageDir, stagedEntitlementsFilename)
		}

		signCmd := x86sim.BuildRCodesignSignCommand(
			x86sim.DefaultRCodesignExecutable,
			bundleID,
			entitlementsPathInPod,
			stagedExec,
		)

		var signStderr bytes.Buffer

		signErr := execRunner.Exec(ctx, execTarget, signCmd.Args(), nil, io.Discard, &signStderr, false)
		if signErr != nil {
			if msg := strings.TrimSpace(signStderr.String()); msg != "" {
				return fmt.Errorf("sign %q with rcodesign: %w: %s", source.BaseName, signErr, msg)
			}

			return fmt.Errorf("sign %q with rcodesign: %w", source.BaseName, signErr)
		}
	}

	if !opts.noTerminate && bundleID != "" {
		terminateBestEffort(ctx, execRunner, execTarget, x86CLI, bundleID)
	}

	err = execRunner.Exec(ctx, execTarget, x86CLI.BuildInstallCommand(stagedTarget).Args(), nil, out, errOut, false)
	if err != nil {
		return fmt.Errorf("install %q on Device %q: %w", source.BaseName, deviceName, err)
	}

	if opts.launch && bundleID != "" {
		err = execRunner.Exec(ctx, execTarget, x86CLI.BuildLaunchCommand(bundleID).Args(), nil, out, errOut, false)
		if err != nil {
			return fmt.Errorf("launch %q on Device %q: %w", bundleID, deviceName, err)
		}
	}

	writeInstallSummary(out, deviceName, bundleID, source.BaseName)

	return nil
}

func terminateBestEffort(
	ctx context.Context,
	execRunner podexec.PodExecutor,
	execTarget processruntime.Target,
	x86CLI *x86sim.CLI,
	bundleID string,
) {
	// Best-effort termination before reinstall: x86sim returns non-zero when the
	// app is not currently running ("nothing to terminate").
	_ = execRunner.Exec(ctx, execTarget, x86CLI.BuildTerminateCommand(bundleID).Args(), nil, io.Discard, io.Discard, false)
}

func cleanupStageDir(
	ctx context.Context,
	execRunner podexec.PodExecutor,
	execTarget processruntime.Target,
	stageDir string,
) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultInstallCleanupTimeout)
	defer cancel()

	_ = execRunner.Exec(cleanupCtx, execTarget, []string{"rm", "-rf", stageDir}, nil, io.Discard, io.Discard, false)
}

func writeInstallSummary(out io.Writer, deviceName, bundleID, fallbackLabel string) {
	label := bundleID
	if label == "" {
		label = fallbackLabel
	}

	_, _ = fmt.Fprintf(out, "Installed %s on Device %s\n", label, deviceName)
}

func newInstallStageID() string {
	return strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
}

func inspectInstallSource(rawSource string) (inspectedSource, error) {
	trimmed := strings.TrimSpace(rawSource)
	if trimmed == "" {
		return inspectedSource{}, errors.New("install source is required")
	}

	if isHTTPURL(trimmed) {
		return inspectedSource{
			Kind: installSourceURL,
			Raw:  trimmed,
		}, nil
	}

	cleanPath := filepath.Clean(trimmed)

	info, err := os.Stat(cleanPath)
	if err != nil {
		return inspectedSource{}, fmt.Errorf("stat source %q: %w", trimmed, err)
	}

	baseName := filepath.Base(cleanPath)
	lowerBase := strings.ToLower(baseName)

	if info.IsDir() {
		switch {
		case strings.HasSuffix(lowerBase, ".app"):
			bundle, inspectErr := inspectAppBundle(cleanPath)
			if inspectErr != nil {
				return inspectedSource{}, inspectErr
			}

			return inspectedSource{
				Kind:           installSourceAppBundle,
				Raw:            trimmed,
				LocalPath:      cleanPath,
				BaseName:       baseName,
				Bundle:         bundle,
				RelExecInStage: bundle.ExecutableName,
			}, nil
		case strings.HasSuffix(lowerBase, ".xcarchive"):
			bundle, relExec := inspectXCArchiveApp(cleanPath)

			return inspectedSource{
				Kind:           installSourceXCArchive,
				Raw:            trimmed,
				LocalPath:      cleanPath,
				BaseName:       baseName,
				Bundle:         bundle,
				RelExecInStage: relExec,
			}, nil
		default:
			return inspectedSource{}, fmt.Errorf("unsupported source directory %q (expected .app or .xcarchive)", trimmed)
		}
	}

	if !isSupportedArchiveFile(lowerBase) {
		return inspectedSource{}, fmt.Errorf(
			"unsupported source file %q (expected .app, .ipa, .xcarchive, .zip, .tar.gz, .tgz, .tar, or http(s):// URL)",
			trimmed,
		)
	}

	return inspectedSource{
		Kind:      installSourceArchiveFile,
		Raw:       trimmed,
		LocalPath: cleanPath,
		BaseName:  baseName,
	}, nil
}

func inspectXCArchiveApp(archiveDir string) (*appBundleInfo, string) {
	appsDir := filepath.Join(archiveDir, "Products", "Applications")

	entries, err := os.ReadDir(appsDir)
	if err != nil {
		return nil, ""
	}

	var matchedApp string

	for _, entry := range entries {
		if strings.HasSuffix(strings.ToLower(entry.Name()), ".app") {
			if matchedApp != "" {
				// Multiple .app bundles in archive: do not guess which one to inspect.
				return nil, ""
			}

			matchedApp = entry.Name()
		}
	}

	if matchedApp == "" {
		return nil, ""
	}

	bundle, err := inspectAppBundle(filepath.Join(appsDir, matchedApp))
	if err != nil {
		return nil, ""
	}

	relExec := ""
	if bundle.ExecutableName != "" {
		relExec = path.Join("Products", "Applications", matchedApp, bundle.ExecutableName)
	}

	return bundle, relExec
}

func isHTTPURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}

	scheme := strings.ToLower(parsed.Scheme)

	return (scheme == "http" || scheme == "https") && parsed.Host != ""
}

func isSupportedArchiveFile(lowerBase string) bool {
	supported := []string{
		".ipa",
		".zip",
		".tar.gz",
		".tgz",
		".tar",
	}
	for _, suffix := range supported {
		if strings.HasSuffix(lowerBase, suffix) {
			return true
		}
	}

	return false
}

func shouldSkipInstallEntry(baseName string) bool {
	return baseName == ".DS_Store" || baseName == "__MACOSX" || strings.HasPrefix(baseName, "._")
}

func uploadInstallPayload(
	ctx context.Context,
	execRunner podexec.PodExecutor,
	execTarget processruntime.Target,
	stageDir string,
	localPath string,
	baseName string,
	entitlementsXML []byte,
) error {
	pipeReader, pipeWriter := io.Pipe()

	var (
		packErr error
		wg      sync.WaitGroup
	)

	wg.Go(func() {
		packErr = packInstallTar(pipeWriter, localPath, baseName, entitlementsXML)
		_ = pipeWriter.CloseWithError(packErr)
	})

	var stderr bytes.Buffer

	extractCmd := []string{
		"sh",
		"-ec",
		`mkdir -p "$1" && tar -xf - -C "$1"`,
		"--",
		stageDir,
	}

	execErr := execRunner.Exec(ctx, execTarget, extractCmd, pipeReader, io.Discard, &stderr, false)
	_ = pipeReader.CloseWithError(execErr)

	wg.Wait()

	// When the remote tar exits early, execErr closes the pipe and packErr only
	// wraps it. Report execErr in that case, because it comes with stderr.
	if packErr != nil && !errors.Is(packErr, execErr) {
		return fmt.Errorf("pack tar stream: %w", packErr)
	}

	if execErr != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("extract payload in Pod: %w: %s", execErr, msg)
		}

		return fmt.Errorf("extract payload in Pod: %w", execErr)
	}

	return nil
}

// packInstallTar writes localPath under payload/<baseName> (plus an optional
// entitlements.plist entry at the archive root) while filtering macOS
// AppleDouble (._*), .DS_Store, and __MACOSX metadata entries.
func packInstallTar(w io.Writer, localPath, baseName string, entitlementsXML []byte) error {
	cleanPath := filepath.Clean(localPath)

	info, err := os.Stat(cleanPath)
	if err != nil {
		return fmt.Errorf("stat %q: %w", cleanPath, err)
	}

	tw := tar.NewWriter(w)
	archiveRoot := path.Join(stagedPayloadSubdir, baseName)

	if len(entitlementsXML) > 0 {
		entHeader := &tar.Header{
			Name:     stagedEntitlementsFilename,
			Mode:     0o600,
			Size:     int64(len(entitlementsXML)),
			Typeflag: tar.TypeReg,
			Format:   tar.FormatPAX,
		}

		err = tw.WriteHeader(entHeader)
		if err != nil {
			return fmt.Errorf("write entitlements tar header: %w", err)
		}

		_, err = tw.Write(entitlementsXML)
		if err != nil {
			return fmt.Errorf("write entitlements tar body: %w", err)
		}
	}

	if !info.IsDir() {
		err = writeTarEntry(tw, cleanPath, archiveRoot, info)
		if err != nil {
			return err
		}

		err = tw.Close()
		if err != nil {
			return fmt.Errorf("close tar writer: %w", err)
		}

		return nil
	}

	walkRoot := cleanPath

	resolved, evalErr := filepath.EvalSymlinks(cleanPath)
	if evalErr == nil {
		walkRoot = resolved
	}

	err = filepath.WalkDir(walkRoot, func(currentPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if currentPath != walkRoot && shouldSkipInstallEntry(entry.Name()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}

			return nil
		}

		rel, relErr := filepath.Rel(walkRoot, currentPath)
		if relErr != nil {
			return fmt.Errorf("relative path for %q: %w", currentPath, relErr)
		}

		entryInfo, infoErr := entry.Info()
		if infoErr != nil {
			return fmt.Errorf("stat %q: %w", currentPath, infoErr)
		}

		archiveName := archiveRoot
		if rel != "." {
			archiveName = path.Join(archiveRoot, filepath.ToSlash(rel))
		}

		return writeTarEntry(tw, currentPath, archiveName, entryInfo)
	})
	if err != nil {
		return fmt.Errorf("walk %q: %w", cleanPath, err)
	}

	err = tw.Close()
	if err != nil {
		return fmt.Errorf("close tar writer: %w", err)
	}

	return nil
}

func writeTarEntry(tw *tar.Writer, hostPath, archiveName string, info fs.FileInfo) error {
	linkTarget := ""

	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(hostPath)
		if err != nil {
			return fmt.Errorf("readlink %q: %w", hostPath, err)
		}

		linkTarget = target
	case info.Mode().IsRegular(), info.IsDir():
	default:
		return fmt.Errorf("unsupported file mode for %q: %s", hostPath, info.Mode())
	}

	header, err := tar.FileInfoHeader(info, linkTarget)
	if err != nil {
		return fmt.Errorf("tar header for %q: %w", hostPath, err)
	}

	header.Name = archiveName
	if info.IsDir() {
		header.Name += "/"
	}

	header.Uid = 0
	header.Gid = 0
	header.Uname = ""
	header.Gname = ""
	header.Format = tar.FormatPAX

	err = tw.WriteHeader(header)
	if err != nil {
		return fmt.Errorf("write tar header %q: %w", archiveName, err)
	}

	if !info.Mode().IsRegular() {
		return nil
	}

	file, err := os.Open(hostPath)
	if err != nil {
		return fmt.Errorf("open %q: %w", hostPath, err)
	}

	_, copyErr := io.Copy(tw, file)

	return errors.Join(copyErr, file.Close())
}
