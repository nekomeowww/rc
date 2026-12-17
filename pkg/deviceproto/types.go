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

// Package deviceproto defines shared wire constants, request/response payloads,
// and an HTTP client for communicating with in-Pod rc-kube device daemons and
// the rc-data-plane-gateway device proxy.
package deviceproto

import "time"

const (
	// DefaultControlPort is the default in-Pod HTTP port serving the rc-kube device control API.
	DefaultControlPort int32 = 44773
	// DefaultStreamPort is the default in-Pod port serving live screen streams (WebCodecs / WebRTC signaling).
	DefaultStreamPort int32 = 7380
	// AccessTokenSecretKey is the key name inside the per-Device access token Secret.
	AccessTokenSecretKey = "token"
)

// Route paths exposed by the device control HTTP server.
const (
	PathHealth        = "/health"
	PathInfo          = "/info"
	PathActivity      = "/activity"
	PathInstallApp    = "/apps/install"
	PathLaunchApp     = "/apps/launch"
	PathTap           = "/input/tap"
	PathSwipe         = "/input/swipe"
	PathType          = "/input/type"
	PathButton        = "/input/button"
	PathFold          = "/input/fold"
	PathRotate        = "/input/rotate"
	PathScreenshot    = "/screenshot"
	PathSnapshot      = "/snapshot"
	PathLogs          = "/logs"
	PathStreamSession = "/stream/session"
	PathPause         = "/lifecycle/pause"
	PathResume        = "/lifecycle/resume"
)

// DeviceInfo describes the live identity, state, and form factor of a running Device.
type DeviceInfo struct {
	Name                 string   `json:"name"`
	Platform             string   `json:"platform"`
	Driver               string   `json:"driver"`
	Model                string   `json:"model"`
	State                string   `json:"state"`
	OSVersion            string   `json:"osVersion,omitempty"`
	OSBuild              string   `json:"osBuild,omitempty"`
	Category             string   `json:"category,omitempty"`
	ScreenWidth          int32    `json:"screenWidth,omitempty"`
	ScreenHeight         int32    `json:"screenHeight,omitempty"`
	UnfoldedScreenWidth  int32    `json:"unfoldedScreenWidth,omitempty"`
	UnfoldedScreenHeight int32    `json:"unfoldedScreenHeight,omitempty"`
	Foldable             bool     `json:"foldable,omitempty"`
	Buttons              []string `json:"buttons,omitempty"`
}

// ActivityResponse reports the latest observed API and display stream activity
// so the Device controller can decide whether to suspend an idle Device.
type ActivityResponse struct {
	LastActivity       *time.Time `json:"lastActivity,omitempty"`
	LastStreamActivity *time.Time `json:"lastStreamActivity,omitempty"`
	ActiveStreams      int32      `json:"activeStreams"`
}

// InstallAppRequest requests installing an application bundle (.app, .ipa, .apk, or archive)
// from a container path, remote HTTP(S) URL, or uploaded archive.
type InstallAppRequest struct {
	// SourcePath installs from a path already accessible inside the Device Pod.
	SourcePath string `json:"sourcePath,omitempty"`
	// SourceURL downloads the application bundle from an HTTP(S) URL before installing.
	SourceURL string `json:"sourceURL,omitempty"`
	// BundleID is optionally launched immediately when Launch is true.
	BundleID string `json:"bundleID,omitempty"`
	// Launch starts the installed application right after installation succeeds.
	Launch bool `json:"launch,omitempty"`
}

// InstallAppResponse reports the outcome of an app installation.
type InstallAppResponse struct {
	BundleID string `json:"bundleID,omitempty"`
	Launched bool   `json:"launched,omitempty"`
	Output   string `json:"output,omitempty"`
}

// LaunchAppRequest launches an already installed application by bundle/package ID.
type LaunchAppRequest struct {
	BundleID string   `json:"bundleID"`
	Args     []string `json:"args,omitempty"`
}

// TapRequest taps either an accessibility target or pixel coordinates.
type TapRequest struct {
	Target string `json:"target,omitempty"`
	X      int32  `json:"x,omitempty"`
	Y      int32  `json:"y,omitempty"`
}

// SwipeRequest performs a directional or coordinate swipe gesture.
type SwipeRequest struct {
	Direction string `json:"direction,omitempty"`
	FromX     int32  `json:"fromX,omitempty"`
	FromY     int32  `json:"fromY,omitempty"`
	ToX       int32  `json:"toX,omitempty"`
	ToY       int32  `json:"toY,omitempty"`
}

// TypeRequest types text into the currently focused field or an accessibility target.
type TypeRequest struct {
	Text   string `json:"text"`
	Target string `json:"target,omitempty"`
}

// ButtonRequest presses a hardware/edge button with an optional hold duration.
type ButtonRequest struct {
	Button     string `json:"button"`
	DurationMS int32  `json:"durationMs,omitempty"`
}

// FoldRequest sets a foldable device's hinge angle (0-180) or posture.
type FoldRequest struct {
	Angle   *int32 `json:"angle,omitempty"`
	Posture string `json:"posture,omitempty"`
}

// RotateRequest rotates the device orientation (left, right, portrait, landscape).
type RotateRequest struct {
	Direction string `json:"direction"`
}

// StreamSessionResponse returns connection details for live display streaming and MCP.
type StreamSessionResponse struct {
	Transport  string `json:"transport"`
	ControlURL string `json:"controlURL,omitempty"`
	ViewURL    string `json:"viewURL,omitempty"`
	MCPURL     string `json:"mcpURL,omitempty"`
	WebRTCURL  string `json:"webrtcURL,omitempty"`
	Port       int32  `json:"port"`
}
