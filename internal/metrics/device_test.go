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

package metrics

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestDeviceMetrics(t *testing.T) {
	t.Parallel()

	const (
		testPlatform = "AppleiOS"
		testDriver   = "x86Sim"
	)

	t.Run("nil receiver methods are safe", func(t *testing.T) {
		t.Parallel()

		var m *DeviceMetrics

		reg, err := m.RegisterDeviceObserver(nil)
		require.NoError(t, err)
		assert.Nil(t, reg)

		reg, err = m.RegisterRuntimeTelemetryObserver(nil)
		require.NoError(t, err)
		assert.Nil(t, reg)

		m.RecordStart(context.Background(), DeviceStartKindCold, testDriver, DeviceOutcomeSuccess, "", time.Second)
		m.RecordPause(context.Background(), testDriver, DeviceOutcomeSuccess, 10*time.Millisecond)
		m.RecordSuspend(context.Background(), "idle", testDriver, 5*time.Second)
		m.RecordWarmPoolClaim(context.Background(), testDriver, DeviceWarmPoolOutcomeHit)
	})

	t.Run("records counters, histograms, and observable gauges", func(t *testing.T) {
		t.Parallel()

		reader := sdkmetric.NewManualReader()

		provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		defer func() {
			_ = provider.Shutdown(context.Background())
		}()

		m, err := NewDeviceMetrics(provider.Meter(InstrumentationName))
		require.NoError(t, err)

		reg, err := m.RegisterDeviceObserver(func(_ context.Context) ([]DeviceSnapshot, []DeviceWarmPoolSnapshot, error) {
			return []DeviceSnapshot{
				{
					Phase:        "Running",
					Platform:     testPlatform,
					Driver:       testDriver,
					CPULimit:     12,
					CPURequest:   2,
					MemoryLimit:  48 << 30,
					MemoryReq:    4 << 30,
					StorageLimit: 40 << 30,
				},
			}, []DeviceWarmPoolSnapshot{
				{
					Platform: testPlatform,
					Driver:   testDriver,
					Desired:  2,
					Total:    2,
					Ready:    1,
				},
			}, nil
		})
		require.NoError(t, err)

		defer func() {
			_ = reg.Unregister()
		}()

		rtReg, err := m.RegisterRuntimeTelemetryObserver(func(_ context.Context) ([]DeviceRuntimeTelemetrySnapshot, error) {
			return []DeviceRuntimeTelemetrySnapshot{
				{
					Platform:        testPlatform,
					Driver:          testDriver,
					DisplayFPS:      18.5,
					MemoryUsage:     19 << 30,
					GPUTextureCount: 72,
					GPUSamplerCount: 16,
				},
			}, nil
		})
		require.NoError(t, err)

		defer func() {
			_ = rtReg.Unregister()
		}()

		ctx := context.Background()
		m.RecordStart(ctx, DeviceStartKindWake, testDriver, DeviceOutcomeSuccess, "", 19*time.Second)
		m.RecordPause(ctx, testDriver, DeviceOutcomeSuccess, 2*time.Millisecond)
		m.RecordSuspend(ctx, "manual", testDriver, 450*time.Millisecond)
		m.RecordWarmPoolClaim(ctx, testDriver, DeviceWarmPoolOutcomeHit)

		var rm metricdata.ResourceMetrics
		require.NoError(t, reader.Collect(ctx, &rm))

		seen := make(map[string]bool)
		for _, sm := range rm.ScopeMetrics {
			for _, metricItem := range sm.Metrics {
				seen[metricItem.Name] = true
			}
		}

		for _, expected := range []string{
			MetricDeviceCount,
			MetricDeviceCPULimit,
			MetricDeviceMemoryLimit,
			MetricDeviceStorageLimit,
			MetricDeviceWarmPoolReplicas,
			MetricDeviceDisplayFPS,
			MetricDeviceMemoryUsage,
			MetricDeviceGPUTextureCount,
			MetricDeviceGPUSamplerCount,
			MetricDeviceStarts,
			MetricDeviceStartDuration,
			MetricDevicePauseDuration,
			MetricDeviceSuspendDuration,
			MetricDeviceWarmPoolClaims,
		} {
			assert.True(t, seen[expected], "expected metric %q to be collected", expected)
		}
	})
}
