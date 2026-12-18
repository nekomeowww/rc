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
		m.RecordSuspend(context.Background(), DeviceSuspendTriggerIdle, testDriver, 5*time.Second)
		m.RecordWarmPoolClaim(context.Background(), testDriver, DeviceWarmPoolOutcomeHit)
	})

	t.Run("records counters, histograms, and observable gauges with exact values", func(t *testing.T) {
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
		m.RecordSuspend(ctx, DeviceSuspendTriggerManual, testDriver, 450*time.Millisecond)
		m.RecordWarmPoolClaim(ctx, testDriver, DeviceWarmPoolOutcomeHit)

		var rm metricdata.ResourceMetrics
		require.NoError(t, reader.Collect(ctx, &rm))

		byName := make(map[string]metricdata.Metrics)
		for _, sm := range rm.ScopeMetrics {
			for _, item := range sm.Metrics {
				byName[item.Name] = item
			}
		}

		// Verify gauge data points carry exact aggregated values.
		requireInt64GaugeValue(t, byName[MetricDeviceCount], 1)
		requireFloat64GaugeValue(t, byName[MetricDeviceCPULimit], 12)
		requireInt64GaugeValue(t, byName[MetricDeviceMemoryLimit], 48<<30)
		requireInt64GaugeValue(t, byName[MetricDeviceStorageLimit], 40<<30)
		requireFloat64GaugeValue(t, byName[MetricDeviceDisplayFPS], 18.5)
		requireInt64GaugeValue(t, byName[MetricDeviceMemoryUsage], 19<<30)
		requireInt64GaugeValue(t, byName[MetricDeviceGPUTextureCount], 72)
		requireInt64GaugeValue(t, byName[MetricDeviceGPUSamplerCount], 16)

		// Verify warm-pool replica gauge emits all 3 state series with expected totals.
		poolGauge, ok := byName[MetricDeviceWarmPoolReplicas].Data.(metricdata.Gauge[int64])
		require.True(t, ok, "expected int64 gauge for %s", MetricDeviceWarmPoolReplicas)
		require.Len(t, poolGauge.DataPoints, 3)

		poolValues := make(map[string]int64, 3)
		for _, dp := range poolGauge.DataPoints {
			stateAttr, exists := dp.Attributes.Value(AttrDeviceWarmPoolState)
			require.True(t, exists)

			poolValues[stateAttr.AsString()] = dp.Value
		}

		assert.Equal(t, map[string]int64{
			string(DeviceWarmPoolStateDesired): 2,
			string(DeviceWarmPoolStateTotal):   2,
			string(DeviceWarmPoolStateReady):   1,
		}, poolValues)

		// Verify counters and duration histograms record values in seconds.
		requireInt64SumValue(t, byName[MetricDeviceStarts], 1)
		requireInt64SumValue(t, byName[MetricDeviceWarmPoolClaims], 1)
		requireFloat64Histogram(t, byName[MetricDeviceStartDuration], 1, 19.0)
		requireFloat64Histogram(t, byName[MetricDevicePauseDuration], 1, 0.002)
		requireFloat64Histogram(t, byName[MetricDeviceSuspendDuration], 1, 0.45)
	})
}

func requireInt64GaugeValue(t *testing.T, m metricdata.Metrics, want int64) {
	t.Helper()

	gauge, ok := m.Data.(metricdata.Gauge[int64])
	require.True(t, ok, "expected int64 gauge for %s", m.Name)
	require.Len(t, gauge.DataPoints, 1, "expected 1 data point for %s", m.Name)
	assert.Equal(t, want, gauge.DataPoints[0].Value, "unexpected value for %s", m.Name)
}

func requireFloat64GaugeValue(t *testing.T, m metricdata.Metrics, want float64) {
	t.Helper()

	gauge, ok := m.Data.(metricdata.Gauge[float64])
	require.True(t, ok, "expected float64 gauge for %s", m.Name)
	require.Len(t, gauge.DataPoints, 1, "expected 1 data point for %s", m.Name)
	assert.InDelta(t, want, gauge.DataPoints[0].Value, 1e-9, "unexpected value for %s", m.Name)
}

func requireInt64SumValue(t *testing.T, m metricdata.Metrics, want int64) {
	t.Helper()

	sum, ok := m.Data.(metricdata.Sum[int64])
	require.True(t, ok, "expected int64 sum for %s", m.Name)
	require.Len(t, sum.DataPoints, 1, "expected 1 data point for %s", m.Name)
	assert.Equal(t, want, sum.DataPoints[0].Value, "unexpected sum for %s", m.Name)
}

func requireFloat64Histogram(t *testing.T, m metricdata.Metrics, wantCount uint64, wantSum float64) {
	t.Helper()

	hist, ok := m.Data.(metricdata.Histogram[float64])
	require.True(t, ok, "expected float64 histogram for %s", m.Name)
	require.Len(t, hist.DataPoints, 1, "expected 1 data point for %s", m.Name)
	assert.Equal(t, wantCount, hist.DataPoints[0].Count, "unexpected count for %s", m.Name)
	assert.InDelta(t, wantSum, hist.DataPoints[0].Sum, 1e-6, "unexpected sum for %s", m.Name)
}
