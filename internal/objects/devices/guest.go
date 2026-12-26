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
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
)

// DesiredState returns the desired state of dev, which is Running when the
// spec leaves it empty.
func DesiredState(dev *devicesv1alpha1.Device) devicesv1alpha1.DeviceDesiredState {
	if dev.Spec.DesiredState == "" {
		return devicesv1alpha1.DeviceDesiredStateRunning
	}

	return dev.Spec.DesiredState
}

// NOTICE: reconcilex caps condition messages at 1024 runes and keeps their
// head. A guest failure puts its cause at the end of a long log, so the
// message is trimmed here, keeping the tail, before it reaches a condition.
const MaxGuestMessageRunes = 1000

// TrimGuestMessage bounds a message from the in-Pod lifecycle service to
// MaxGuestMessageRunes, keeping its tail.
func TrimGuestMessage(msg string) string {
	runes := []rune(msg)
	if len(runes) <= MaxGuestMessageRunes {
		return msg
	}

	const ellipsis = "..."

	return ellipsis + string(runes[len(runes)-(MaxGuestMessageRunes-len(ellipsis)):])
}

// IdleDeadline returns when a running Device becomes idle: idleTimeout after
// the later of runningSince and lastActivity. ok is false while streams are
// active or when idle suspension is disabled.
func IdleDeadline(runningSince, lastActivity *metav1.Time, idleTimeout time.Duration, activeStreams int32) (time.Time, bool) {
	if idleTimeout <= 0 || activeStreams > 0 || runningSince == nil {
		return time.Time{}, false
	}

	lastActive := runningSince.Time
	if lastActivity != nil && lastActivity.After(lastActive) {
		lastActive = lastActivity.Time
	}

	return lastActive.Add(idleTimeout), true
}
