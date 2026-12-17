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

package deviceproto

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultHTTPTimeout = 60 * time.Second

// Option configures a Client. Options only record configuration values.
type Option func(*clientConfig)

type clientConfig struct {
	token      string
	httpClient *http.Client
}

// WithToken configures the bearer token sent in the Authorization header.
func WithToken(token string) Option {
	return func(cfg *clientConfig) {
		cfg.token = strings.TrimSpace(token)
	}
}

// WithHTTPClient configures the underlying HTTP client used for requests.
func WithHTTPClient(hc *http.Client) Option {
	return func(cfg *clientConfig) {
		cfg.httpClient = hc
	}
}

// UploadInstallRequest describes a local archive streamed directly to a Device for installation.
type UploadInstallRequest struct {
	Filename string
	Body     io.Reader
	BundleID string
	Launch   bool
}

// Client talks to an rc-kube device control server or rc-data-plane-gateway device proxy.
type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

// NewClient constructs a device control HTTP client targeting baseURL.
func NewClient(baseURL string, opts ...Option) *Client {
	cfg := clientConfig{
		httpClient: &http.Client{Timeout: defaultHTTPTimeout},
	}

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	if cfg.httpClient == nil {
		cfg.httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}

	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		token:      cfg.token,
		httpClient: cfg.httpClient,
	}
}

// FetchInfo retrieves live device metadata and form-factor information.
func (c *Client) FetchInfo(ctx context.Context) (*DeviceInfo, error) {
	var out DeviceInfo

	err := c.doJSON(ctx, http.MethodGet, PathInfo, nil, &out)
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// FetchActivity retrieves the latest control API and stream activity timestamps.
func (c *Client) FetchActivity(ctx context.Context) (*ActivityResponse, error) {
	var out ActivityResponse

	err := c.doJSON(ctx, http.MethodGet, PathActivity, nil, &out)
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// InstallApp installs an application from a URL or in-Pod path.
func (c *Client) InstallApp(ctx context.Context, req InstallAppRequest) (*InstallAppResponse, error) {
	var out InstallAppResponse

	err := c.doJSON(ctx, http.MethodPost, PathInstallApp, req, &out)
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// UploadAndInstallApp streams a local application archive (.tar.gz / .zip / .ipa / .apk)
// directly to the Device for one-click installation.
func (c *Client) UploadAndInstallApp(ctx context.Context, req UploadInstallRequest) (*InstallAppResponse, error) {
	query := url.Values{}
	if req.Filename != "" {
		query.Set("filename", req.Filename)
	}

	if req.BundleID != "" {
		query.Set("bundleID", req.BundleID)
	}

	if req.Launch {
		query.Set("launch", "true")
	}

	route := PathInstallApp
	if encoded := query.Encode(); encoded != "" {
		route += "?" + encoded
	}

	body, err := c.doRequest(ctx, http.MethodPut, route, "application/octet-stream", req.Body)
	if err != nil {
		return nil, err
	}

	var out InstallAppResponse
	if len(body) > 0 {
		err := json.Unmarshal(body, &out)
		if err != nil {
			return nil, fmt.Errorf("decode install response: %w", err)
		}
	}

	return &out, nil
}

// LaunchApp launches an installed application by bundle/package ID.
func (c *Client) LaunchApp(ctx context.Context, req LaunchAppRequest) error {
	return c.doJSON(ctx, http.MethodPost, PathLaunchApp, req, nil)
}

// SendButton presses a hardware or edge button on the device.
func (c *Client) SendButton(ctx context.Context, req ButtonRequest) error {
	return c.doJSON(ctx, http.MethodPost, PathButton, req, nil)
}

// SendTap taps a coordinate or accessibility target on the device.
func (c *Client) SendTap(ctx context.Context, req TapRequest) error {
	return c.doJSON(ctx, http.MethodPost, PathTap, req, nil)
}

// SendSwipe swipes on the device screen.
func (c *Client) SendSwipe(ctx context.Context, req SwipeRequest) error {
	return c.doJSON(ctx, http.MethodPost, PathSwipe, req, nil)
}

// SendType enters text on the device.
func (c *Client) SendType(ctx context.Context, req TypeRequest) error {
	return c.doJSON(ctx, http.MethodPost, PathType, req, nil)
}

// SendFold sets the hinge angle or posture on a foldable device.
func (c *Client) SendFold(ctx context.Context, req FoldRequest) error {
	return c.doJSON(ctx, http.MethodPost, PathFold, req, nil)
}

// SendRotate rotates the device orientation.
func (c *Client) SendRotate(ctx context.Context, req RotateRequest) error {
	return c.doJSON(ctx, http.MethodPost, PathRotate, req, nil)
}

// FetchStreamSession retrieves live display streaming endpoints (WebRTC / WebCodecs / MCP).
func (c *Client) FetchStreamSession(ctx context.Context) (*StreamSessionResponse, error) {
	var out StreamSessionResponse

	err := c.doJSON(ctx, http.MethodGet, PathStreamSession, nil, &out)
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// CaptureScreenshot downloads a PNG screenshot of the active device screen.
func (c *Client) CaptureScreenshot(ctx context.Context) ([]byte, error) {
	return c.doRequest(ctx, http.MethodGet, PathScreenshot, "", nil)
}

// Pause freezes the running simulator at 0% CPU while keeping memory warm for sub-300ms resume.
func (c *Client) Pause(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, PathPause, nil, nil)
}

// Resume wakes a paused simulator in under 300ms without cold booting.
func (c *Client) Resume(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, PathResume, nil, nil)
}

func (c *Client) doJSON(ctx context.Context, method, path string, in, out any) error {
	var (
		bodyReader  io.Reader
		contentType string
	)

	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode request %s: %w", path, err)
		}

		bodyReader = bytes.NewReader(raw)
		contentType = "application/json"
	}

	raw, err := c.doRequest(ctx, method, path, contentType, bodyReader)
	if err != nil {
		return err
	}

	if out != nil && len(raw) > 0 {
		err := json.Unmarshal(raw, out)
		if err != nil {
			return fmt.Errorf("decode response %s %s: %w", method, path, err)
		}
	}

	return nil
}

func (c *Client) doRequest(ctx context.Context, method, path, contentType string, body io.Reader) ([]byte, error) {
	httpReq, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, fmt.Errorf("build request %s %s: %w", method, path, err)
	}

	if contentType != "" {
		httpReq.Header.Set("Content-Type", contentType)
	}

	if c.token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("execute %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response %s %s: %w", method, path, err)
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("%s %s failed (%d): %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	return raw, nil
}
