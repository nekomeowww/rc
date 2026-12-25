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

package deviceserver

import (
	"context"
	"errors"
	"time"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
)

var (
	// ErrInvalidArgument indicates a caller supplied an unsupported or out-of-range parameter.
	ErrInvalidArgument = errors.New("invalid argument")
	// ErrFailedPrecondition indicates the guest or host environment is not in a valid state for the operation.
	ErrFailedPrecondition = errors.New("failed precondition")
	// ErrUnimplemented indicates the hardware capability or operation is not supported by this driver.
	ErrUnimplemented = errors.New("unimplemented")
	// ErrGuestNotRunning indicates no live guest process is available for the requested operation.
	ErrGuestNotRunning = errors.New("guest process is not running")
)

// Driver abstracts in-Pod guest lifecycle and physical chassis hardware actions.
// It intentionally excludes guest UI automation (tap, swipe, type, accessibility).
type Driver interface {
	State() (devicev1alpha1.GuestState, string)
	Start(ctx context.Context) (devicev1alpha1.GuestState, error)
	Stop(ctx context.Context, opts ...StopOption) (devicev1alpha1.GuestState, error)
	Reboot(ctx context.Context, opts ...StopOption) (devicev1alpha1.GuestState, error)
	Pause(ctx context.Context) (devicev1alpha1.GuestState, error)
	Resume(ctx context.Context) (devicev1alpha1.GuestState, error)

	HardwareInfo(ctx context.Context) (*devicev1alpha1.GetHardwareInfoResponse, error)
	PressButton(ctx context.Context, button devicev1alpha1.HardwareButton, hold time.Duration) error
	SetFoldState(ctx context.Context, posture devicev1alpha1.FoldPosture, angle *int32) (*devicev1alpha1.SetFoldStateResponse, error)
	SetOrientation(ctx context.Context, orientation devicev1alpha1.Orientation) (*devicev1alpha1.SetOrientationResponse, error)
}
