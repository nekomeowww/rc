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

package volumeclaim

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// ReasonProvisioningFailed is the condition reason reported when a PVC has a
	// Warning event describing a provisioning failure.
	ReasonProvisioningFailed = "StorageProvisioningFailed"

	persistentVolumeClaimKind = "PersistentVolumeClaim"
)

// FailureReason inspects Warning Events targeting claim in its namespace and
// returns ReasonProvisioningFailed with the latest matching event's details.
// Events are compared by timestamp rather than relying on EventList ordering.
func FailureReason(ctx context.Context, reader client.Reader, claim *corev1.PersistentVolumeClaim) (string, string, error) {
	latest, err := latestWarningEvent(ctx, reader, claim)
	if err != nil || latest == nil {
		return "", "", err
	}

	return ReasonProvisioningFailed, fmt.Sprintf("PersistentVolumeClaim provisioning failed: %s: %s", latest.Reason, latest.Message), nil
}

// HasLatestWarningReason reports whether claim's most recent Warning Event has
// Event.Reason equal to reason.
func HasLatestWarningReason(ctx context.Context, reader client.Reader, claim *corev1.PersistentVolumeClaim, reason string) (bool, error) {
	latest, err := latestWarningEvent(ctx, reader, claim)
	if err != nil || latest == nil {
		return false, err
	}

	return latest.Reason == reason, nil
}

func latestWarningEvent(ctx context.Context, reader client.Reader, claim *corev1.PersistentVolumeClaim) (*corev1.Event, error) {
	events := new(corev1.EventList)

	err := reader.List(ctx, events, client.InNamespace(claim.Namespace))
	if err != nil {
		return nil, fmt.Errorf("list PersistentVolumeClaim Events: %w", err)
	}

	var (
		latest   *corev1.Event
		latestAt time.Time
	)

	for i := range events.Items {
		event := &events.Items[i]
		if event.Type != corev1.EventTypeWarning ||
			event.InvolvedObject.Kind != persistentVolumeClaimKind ||
			event.InvolvedObject.Name != claim.Name {
			continue
		}

		if claim.UID != "" && event.InvolvedObject.UID != "" && event.InvolvedObject.UID != claim.UID {
			continue
		}

		ts := eventTimestamp(event)
		if latest == nil || !ts.Before(latestAt) {
			latest = event
			latestAt = ts
		}
	}

	return latest, nil
}

func eventTimestamp(event *corev1.Event) time.Time {
	switch {
	case !event.EventTime.IsZero():
		return event.EventTime.Time
	case !event.LastTimestamp.IsZero():
		return event.LastTimestamp.Time
	case !event.CreationTimestamp.IsZero():
		return event.CreationTimestamp.Time
	default:
		return time.Time{}
	}
}
