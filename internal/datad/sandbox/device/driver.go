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

// Package device implements the in-Pod rc-kube device control HTTP server and
// backend drivers (such as native x86sim without the Python simbox wrapper).
package device

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nekomeowww/rc/pkg/deviceproto"
)

const flagPhone = "--phone"

// Backend abstracts platform-specific device operations (x86sim, adb, hardware bridge)
// behind a single simctl-like interface.
type Backend interface {
	FetchInfo(ctx context.Context) (*deviceproto.DeviceInfo, error)
	InstallApp(ctx context.Context, path string, bundleID string, launch bool) (*deviceproto.InstallAppResponse, error)
	LaunchApp(ctx context.Context, req deviceproto.LaunchAppRequest) error
	Tap(ctx context.Context, req deviceproto.TapRequest) error
	Swipe(ctx context.Context, req deviceproto.SwipeRequest) error
	TypeText(ctx context.Context, req deviceproto.TypeRequest) error
	PressButton(ctx context.Context, req deviceproto.ButtonRequest) error
	SetFold(ctx context.Context, req deviceproto.FoldRequest) error
	Rotate(ctx context.Context, req deviceproto.RotateRequest) error
	CaptureScreenshot(ctx context.Context) ([]byte, error)
	CaptureSnapshot(ctx context.Context) ([]byte, error)
	FetchLogs(ctx context.Context, bundleID string) ([]byte, error)
	FetchStreamSession(ctx context.Context) (*deviceproto.StreamSessionResponse, error)
	Pause(ctx context.Context) error
	Resume(ctx context.Context) error
}

// X86SimConfig configures X86SimBackend.
type X86SimConfig struct {
	BinaryPath      string
	DeviceName      string
	Platform        string
	Driver          string
	Model           string
	OSVersion       string
	OSBuild         string
	StreamPort      int32
	StreamTransport string
	TokenConfigPath string
}

// X86SimBackend drives an iOS simulator directly through the unpacked x86sim Rust
// binary without Python or AppImage wrapper overhead.
type X86SimBackend struct {
	cfg X86SimConfig
}

var _ Backend = (*X86SimBackend)(nil)

// NewX86SimBackend constructs an X86SimBackend from cfg.
func NewX86SimBackend(cfg X86SimConfig) *X86SimBackend {
	if cfg.StreamPort <= 0 {
		cfg.StreamPort = deviceproto.DefaultStreamPort
	}

	if cfg.StreamTransport == "" {
		cfg.StreamTransport = "Auto"
	}

	if cfg.TokenConfigPath == "" {
		home, _ := os.UserHomeDir()
		cfg.TokenConfigPath = filepath.Join(home, ".config", "x86sim", "serve-tokens.json")
	}

	return &X86SimBackend{cfg: cfg}
}

// PrepareAssetLinks creates symlinks for ImageVolume asset mappings specified
// as "mountPath=targetPath" pairs (for example from RC_DEVICE_ASSET_LINKS).
func PrepareAssetLinks(spec string) error {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil
	}

	for entry := range strings.SplitSeq(spec, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		src, dst, ok := strings.Cut(entry, "=")
		if !ok || src == "" || dst == "" {
			return fmt.Errorf("invalid asset link %q: expected mountPath=targetPath", entry)
		}

		err := os.MkdirAll(filepath.Dir(dst), 0o755)
		if err != nil {
			return fmt.Errorf("create parent dir for asset link %s: %w", dst, err)
		}

		info, lstatErr := os.Lstat(dst)
		if lstatErr == nil {
			if info.Mode()&os.ModeSymlink == 0 {
				continue
			}

			_ = os.Remove(dst)
		}

		err = os.Symlink(src, dst)
		if err != nil {
			return fmt.Errorf("symlink asset %s -> %s: %w", dst, src, err)
		}
	}

	return nil
}

func (b *X86SimBackend) FetchInfo(_ context.Context) (*deviceproto.DeviceInfo, error) {
	return &deviceproto.DeviceInfo{
		Name:      b.cfg.DeviceName,
		Platform:  b.cfg.Platform,
		Driver:    b.cfg.Driver,
		Model:     b.cfg.Model,
		State:     "running",
		OSVersion: b.cfg.OSVersion,
		OSBuild:   b.cfg.OSBuild,
	}, nil
}

func (b *X86SimBackend) InstallApp(ctx context.Context, appPath string, bundleID string, launch bool) (*deviceproto.InstallAppResponse, error) {
	out, err := b.run(ctx, flagPhone, b.cfg.DeviceName, "install", appPath)
	if err != nil {
		return nil, fmt.Errorf("x86sim install: %w", err)
	}

	resp := &deviceproto.InstallAppResponse{
		BundleID: bundleID,
		Output:   strings.TrimSpace(string(out)),
	}
	if launch && bundleID != "" {
		err := b.LaunchApp(ctx, deviceproto.LaunchAppRequest{BundleID: bundleID})
		if err != nil {
			return resp, err
		}

		resp.Launched = true
	}

	return resp, nil
}

func (b *X86SimBackend) LaunchApp(ctx context.Context, req deviceproto.LaunchAppRequest) error {
	args := make([]string, 0, 4+len(req.Args))
	args = append(args, flagPhone, b.cfg.DeviceName, "launch", req.BundleID)
	args = append(args, req.Args...)
	_, err := b.run(ctx, args...)

	return err
}

func (b *X86SimBackend) Tap(ctx context.Context, req deviceproto.TapRequest) error {
	args := make([]string, 0, 5)

	args = append(args, flagPhone, b.cfg.DeviceName, "tap")
	if req.Target != "" {
		args = append(args, req.Target)
	} else {
		args = append(args, strconv.Itoa(int(req.X)), strconv.Itoa(int(req.Y)))
	}

	_, err := b.run(ctx, args...)

	return err
}

func (b *X86SimBackend) Swipe(ctx context.Context, req deviceproto.SwipeRequest) error {
	args := make([]string, 0, 7)

	args = append(args, flagPhone, b.cfg.DeviceName, "swipe")
	if req.Direction != "" {
		args = append(args, req.Direction)
	} else {
		args = append(args,
			strconv.Itoa(int(req.FromX)),
			strconv.Itoa(int(req.FromY)),
			strconv.Itoa(int(req.ToX)),
			strconv.Itoa(int(req.ToY)),
		)
	}

	_, err := b.run(ctx, args...)

	return err
}

func (b *X86SimBackend) TypeText(ctx context.Context, req deviceproto.TypeRequest) error {
	_, err := b.run(ctx, flagPhone, b.cfg.DeviceName, "type", req.Text)

	return err
}

func (b *X86SimBackend) PressButton(ctx context.Context, req deviceproto.ButtonRequest) error {
	args := make([]string, 0, 6)

	args = append(args, flagPhone, b.cfg.DeviceName, "button", req.Button)
	if req.DurationMS > 0 {
		args = append(args, "--ms", strconv.Itoa(int(req.DurationMS)))
	}

	_, err := b.run(ctx, args...)

	return err
}

func (b *X86SimBackend) SetFold(ctx context.Context, req deviceproto.FoldRequest) error {
	args := make([]string, 0, 5)

	args = append(args, flagPhone, b.cfg.DeviceName, "fold")
	if req.Angle != nil {
		args = append(args, "--angle", strconv.Itoa(int(*req.Angle)))
	} else if req.Posture != "" {
		args = append(args, "--posture", req.Posture)
	}

	_, err := b.run(ctx, args...)

	return err
}

func (b *X86SimBackend) Rotate(ctx context.Context, req deviceproto.RotateRequest) error {
	_, err := b.run(ctx, flagPhone, b.cfg.DeviceName, "rotate", req.Direction)

	return err
}

func (b *X86SimBackend) CaptureScreenshot(ctx context.Context) ([]byte, error) {
	tmpFile, err := os.CreateTemp("", fmt.Sprintf("rc-device-%s-*.png", b.cfg.DeviceName))
	if err != nil {
		return nil, fmt.Errorf("create temp screenshot file: %w", err)
	}

	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()

	defer func() { _ = os.Remove(tmpPath) }()

	_, err = b.run(ctx, flagPhone, b.cfg.DeviceName, "screenshot", tmpPath)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, fmt.Errorf("read captured screenshot: %w", err)
	}

	return data, nil
}

func (b *X86SimBackend) CaptureSnapshot(ctx context.Context) ([]byte, error) {
	return b.run(ctx, flagPhone, b.cfg.DeviceName, "snapshot")
}

func (b *X86SimBackend) FetchLogs(ctx context.Context, bundleID string) ([]byte, error) {
	args := make([]string, 0, 4)

	args = append(args, flagPhone, b.cfg.DeviceName, "logs")
	if bundleID != "" {
		args = append(args, bundleID)
	}

	return b.run(ctx, args...)
}

type serveTokenEntry struct {
	Token string `json:"token"`
	Role  string `json:"role"`
}

func (b *X86SimBackend) FetchStreamSession(_ context.Context) (*deviceproto.StreamSessionResponse, error) {
	resp := &deviceproto.StreamSessionResponse{
		Transport: b.cfg.StreamTransport,
		Port:      b.cfg.StreamPort,
		MCPURL:    fmt.Sprintf("http://127.0.0.1:%d/mcp", b.cfg.StreamPort),
	}

	raw, err := os.ReadFile(b.cfg.TokenConfigPath)
	if err == nil {
		var entries []serveTokenEntry
		if json.Unmarshal(raw, &entries) == nil {
			for _, entry := range entries {
				switch entry.Role {
				case "control":
					resp.ControlURL = fmt.Sprintf("http://127.0.0.1:%d/?t=%s", b.cfg.StreamPort, entry.Token)
				case "view":
					resp.ViewURL = fmt.Sprintf("http://127.0.0.1:%d/?t=%s", b.cfg.StreamPort, entry.Token)
				}
			}
		}
	}

	return resp, nil
}

func (b *X86SimBackend) Pause(ctx context.Context) error {
	_, err := b.run(ctx, "pause", b.cfg.DeviceName)

	return err
}

func (b *X86SimBackend) Resume(ctx context.Context) error {
	_, err := b.run(ctx, "resume", b.cfg.DeviceName)

	return err
}

func (b *X86SimBackend) run(ctx context.Context, args ...string) ([]byte, error) {
	bin := b.cfg.BinaryPath
	if bin == "" {
		bin = resolveX86SimBinary()
	}

	cmd := exec.CommandContext(ctx, bin, args...)

	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%s %s: %w (%s)", bin, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}

	return out, nil
}

func resolveX86SimBinary() string {
	if envBin := strings.TrimSpace(os.Getenv("RC_X86SIM_BIN")); envBin != "" {
		return envBin
	}

	pathBin, err := exec.LookPath("x86sim")
	if err == nil {
		return pathBin
	}

	home, _ := os.UserHomeDir()

	matches, _ := filepath.Glob(filepath.Join(home, ".local", "share", "x86sim", "app", "*", "tools", "launcher", "target", "release", "x86sim"))
	if len(matches) > 0 {
		return matches[len(matches)-1]
	}

	return "x86sim"
}
