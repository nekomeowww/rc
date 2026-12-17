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

package device

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/nekomeowww/rc/pkg/apierrors"
	"github.com/nekomeowww/rc/pkg/deviceproto"
	"github.com/nekomeowww/rc/pkg/echox"
)

// ServerOption configures a device control HTTP Server.
type ServerOption func(*Server)

// WithAccessToken enables bearer-token authentication on all non-health endpoints.
func WithAccessToken(token string) ServerOption {
	return func(s *Server) {
		s.token = strings.TrimSpace(token)
	}
}

// WithActivityTracker injects a shared ActivityTracker.
func WithActivityTracker(tracker *ActivityTracker) ServerOption {
	return func(s *Server) {
		s.activity = tracker
	}
}

// Server serves the unified device control HTTP API inside a Device Pod.
type Server struct {
	backend  Backend
	token    string
	activity *ActivityTracker
	echo     *echo.Echo
}

// NewServer constructs an HTTP server exposing deviceproto endpoints backed by backend.
func NewServer(backend Backend, opts ...ServerOption) *Server {
	srv := &Server{
		backend:  backend,
		activity: NewActivityTracker(nil),
	}

	for _, opt := range opts {
		if opt != nil {
			opt(srv)
		}
	}

	router := echo.New()
	router.GET(deviceproto.PathHealth, echox.Wrap(func(_ *echo.Context) (echox.Response, error) {
		return echox.NoContentResponse{Status: http.StatusOK}, nil
	}))

	api := router.Group("", srv.authMiddleware, srv.activityMiddleware)
	api.GET(deviceproto.PathInfo, echox.Wrap(srv.handleInfo))
	api.GET(deviceproto.PathActivity, echox.Wrap(srv.handleActivity))
	api.POST(deviceproto.PathInstallApp, echox.Wrap(srv.handleInstallAppJSON))
	api.PUT(deviceproto.PathInstallApp, echox.Wrap(srv.handleInstallAppUpload))
	api.POST(deviceproto.PathLaunchApp, echox.Wrap(srv.handleLaunchApp))
	api.POST(deviceproto.PathTap, echox.Wrap(srv.handleTap))
	api.POST(deviceproto.PathSwipe, echox.Wrap(srv.handleSwipe))
	api.POST(deviceproto.PathType, echox.Wrap(srv.handleType))
	api.POST(deviceproto.PathButton, echox.Wrap(srv.handleButton))
	api.POST(deviceproto.PathFold, echox.Wrap(srv.handleFold))
	api.POST(deviceproto.PathRotate, echox.Wrap(srv.handleRotate))
	api.GET(deviceproto.PathScreenshot, echox.Wrap(srv.handleScreenshot))
	api.GET(deviceproto.PathSnapshot, echox.Wrap(srv.handleSnapshot))
	api.GET(deviceproto.PathLogs, echox.Wrap(srv.handleLogs))
	api.GET(deviceproto.PathStreamSession, echox.Wrap(srv.handleStreamSession))
	api.POST(deviceproto.PathPause, echox.Wrap(srv.handlePause))
	api.POST(deviceproto.PathResume, echox.Wrap(srv.handleResume))

	srv.echo = router

	return srv
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	return s.echo
}

func (s *Server) authMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		if s.token == "" {
			return c.JSON(http.StatusUnauthorized, apierrors.Unauthorized("device access token is not configured"))
		}

		header := strings.TrimSpace(c.Request().Header.Get("Authorization"))

		provided, hasPrefix := strings.CutPrefix(header, "Bearer ")
		if !hasPrefix || subtle.ConstantTimeCompare([]byte(provided), []byte(s.token)) != 1 {
			return c.JSON(http.StatusUnauthorized, apierrors.Unauthorized("invalid or missing bearer token"))
		}

		return next(c)
	}
}

func (s *Server) activityMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		if c.Request().URL.Path != deviceproto.PathActivity {
			s.activity.RecordAPI()
		}

		return next(c)
	}
}

func (s *Server) handleInfo(c *echo.Context) (echox.Response, error) {
	info, err := s.backend.FetchInfo(c.Request().Context())
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.JSON(http.StatusOK, info), nil
}

func (s *Server) handleActivity(_ *echo.Context) (echox.Response, error) {
	return echox.JSON(http.StatusOK, s.activity.Snapshot()), nil
}

func (s *Server) handleInstallAppJSON(c *echo.Context) (echox.Response, error) {
	var req deviceproto.InstallAppRequest

	err := json.NewDecoder(c.Request().Body).Decode(&req)
	if err != nil {
		return nil, apierrors.BadRequest("invalid install request JSON")
	}

	sourcePath := strings.TrimSpace(req.SourcePath)
	if sourcePath == "" && strings.TrimSpace(req.SourceURL) != "" {
		downloaded, cleanup, err := stageAppFromURL(c.Request().Context(), req.SourceURL)
		if err != nil {
			return nil, apierrors.BadRequest(err.Error())
		}
		defer cleanup()

		sourcePath = downloaded
	}

	if sourcePath == "" {
		return nil, apierrors.BadRequest("sourcePath or sourceURL is required")
	}

	resp, err := s.backend.InstallApp(c.Request().Context(), sourcePath, req.BundleID, req.Launch)
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.JSON(http.StatusOK, resp), nil
}

func (s *Server) handleInstallAppUpload(c *echo.Context) (echox.Response, error) {
	stagedPath, cleanup, err := stageAppReader(c.QueryParam("filename"), c.Request().Body)
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}
	defer cleanup()

	bundleID := strings.TrimSpace(c.QueryParam("bundleID"))
	launch := strings.EqualFold(strings.TrimSpace(c.QueryParam("launch")), "true")

	resp, err := s.backend.InstallApp(c.Request().Context(), stagedPath, bundleID, launch)
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.JSON(http.StatusOK, resp), nil
}

func (s *Server) handleLaunchApp(c *echo.Context) (echox.Response, error) {
	var req deviceproto.LaunchAppRequest

	err := json.NewDecoder(c.Request().Body).Decode(&req)
	if err != nil || strings.TrimSpace(req.BundleID) == "" {
		return nil, apierrors.BadRequest("bundleID is required")
	}

	err = s.backend.LaunchApp(c.Request().Context(), req)
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.NoContentResponse{Status: http.StatusNoContent}, nil
}

func (s *Server) handleTap(c *echo.Context) (echox.Response, error) {
	var req deviceproto.TapRequest

	err := json.NewDecoder(c.Request().Body).Decode(&req)
	if err != nil {
		return nil, apierrors.BadRequest("invalid tap request")
	}

	err = s.backend.Tap(c.Request().Context(), req)
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.NoContentResponse{Status: http.StatusNoContent}, nil
}

func (s *Server) handleSwipe(c *echo.Context) (echox.Response, error) {
	var req deviceproto.SwipeRequest

	err := json.NewDecoder(c.Request().Body).Decode(&req)
	if err != nil {
		return nil, apierrors.BadRequest("invalid swipe request")
	}

	err = s.backend.Swipe(c.Request().Context(), req)
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.NoContentResponse{Status: http.StatusNoContent}, nil
}

func (s *Server) handleType(c *echo.Context) (echox.Response, error) {
	var req deviceproto.TypeRequest

	err := json.NewDecoder(c.Request().Body).Decode(&req)
	if err != nil {
		return nil, apierrors.BadRequest("invalid type request")
	}

	err = s.backend.TypeText(c.Request().Context(), req)
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.NoContentResponse{Status: http.StatusNoContent}, nil
}

func (s *Server) handleButton(c *echo.Context) (echox.Response, error) {
	var req deviceproto.ButtonRequest

	err := json.NewDecoder(c.Request().Body).Decode(&req)
	if err != nil || strings.TrimSpace(req.Button) == "" {
		return nil, apierrors.BadRequest("button is required")
	}

	err = s.backend.PressButton(c.Request().Context(), req)
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.NoContentResponse{Status: http.StatusNoContent}, nil
}

func (s *Server) handleFold(c *echo.Context) (echox.Response, error) {
	var req deviceproto.FoldRequest

	err := json.NewDecoder(c.Request().Body).Decode(&req)
	if err != nil {
		return nil, apierrors.BadRequest("invalid fold request")
	}

	err = s.backend.SetFold(c.Request().Context(), req)
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.NoContentResponse{Status: http.StatusNoContent}, nil
}

func (s *Server) handleRotate(c *echo.Context) (echox.Response, error) {
	var req deviceproto.RotateRequest

	err := json.NewDecoder(c.Request().Body).Decode(&req)
	if err != nil || strings.TrimSpace(req.Direction) == "" {
		return nil, apierrors.BadRequest("direction is required")
	}

	err = s.backend.Rotate(c.Request().Context(), req)
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.NoContentResponse{Status: http.StatusNoContent}, nil
}

func (s *Server) handleScreenshot(c *echo.Context) (echox.Response, error) {
	data, err := s.backend.CaptureScreenshot(c.Request().Context())
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.BytesResponse{
		Status:      http.StatusOK,
		ContentType: "image/png",
		Data:        data,
	}, nil
}

func (s *Server) handleSnapshot(c *echo.Context) (echox.Response, error) {
	data, err := s.backend.CaptureSnapshot(c.Request().Context())
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.BytesResponse{
		Status:      http.StatusOK,
		ContentType: "application/json",
		Data:        data,
	}, nil
}

func (s *Server) handleLogs(c *echo.Context) (echox.Response, error) {
	data, err := s.backend.FetchLogs(c.Request().Context(), strings.TrimSpace(c.QueryParam("bundleID")))
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.BytesResponse{
		Status:      http.StatusOK,
		ContentType: "text/plain; charset=utf-8",
		Data:        data,
	}, nil
}

func (s *Server) handleStreamSession(c *echo.Context) (echox.Response, error) {
	session, err := s.backend.FetchStreamSession(c.Request().Context())
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.JSON(http.StatusOK, session), nil
}

func (s *Server) handlePause(c *echo.Context) (echox.Response, error) {
	err := s.backend.Pause(c.Request().Context())
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.NoContentResponse{Status: http.StatusNoContent}, nil
}

func (s *Server) handleResume(c *echo.Context) (echox.Response, error) {
	err := s.backend.Resume(c.Request().Context())
	if err != nil {
		return nil, apierrors.Internal(err.Error())
	}

	return echox.NoContentResponse{Status: http.StatusNoContent}, nil
}
