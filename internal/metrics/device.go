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
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
)

// Metric names for Device telemetry.
const (
	MetricDeviceCount            = "rc.device.count"
	MetricDeviceCPULimit         = "rc.device.resource.cpu.limit"
	MetricDeviceCPURequest       = "rc.device.resource.cpu.request"
	MetricDeviceMemoryLimit      = "rc.device.resource.memory.limit"
	MetricDeviceMemoryRequest    = "rc.device.resource.memory.request"
	MetricDeviceStorageLimit     = "rc.device.resource.storage.limit"
	MetricDeviceStarts           = "rc.device.starts"
	MetricDeviceStartDuration    = "rc.device.start.duration"
	MetricDevicePauseDuration    = "rc.device.pause.duration"
	MetricDeviceSuspendDuration  = "rc.device.suspend.duration"
	MetricDeviceWarmPoolReplicas = "rc.device.warmpool.replicas"
	MetricDeviceWarmPoolClaims   = "rc.device.warmpool.claims"
	MetricDeviceDisplayFPS       = "rc.device.display.fps"
	MetricDeviceMemoryUsage      = "rc.device.memory.usage"
	MetricDeviceGPUTextureCount  = "rc.device.gpu.texture.count"
	MetricDeviceGPUSamplerCount  = "rc.device.gpu.sampler.count"
)

// Attribute keys for Device telemetry.
const (
	AttrDevicePhase           = attribute.Key("rc.device.phase")
	AttrDevicePlatform        = attribute.Key("rc.device.platform")
	AttrDeviceDriver          = attribute.Key("rc.device.driver")
	AttrDeviceStartKind       = attribute.Key("rc.device.start.kind")
	AttrDeviceOutcome         = attribute.Key("rc.device.outcome")
	AttrDeviceSuspendTrigger  = attribute.Key("rc.device.suspend.trigger")
	AttrDeviceWarmPoolState   = attribute.Key("rc.device.warmpool.state")
	AttrDeviceWarmPoolOutcome = attribute.Key("rc.device.warmpool.outcome")
)

// DeviceStartKind classifies how a Device transition to Running was initiated.
type DeviceStartKind string

// DeviceOutcome records whether a Device lifecycle operation succeeded or failed.
type DeviceOutcome string

// DeviceWarmPoolState classifies a DeviceWarmPool replica count gauge series.
type DeviceWarmPoolState string

// DeviceWarmPoolOutcome records the outcome of a DeviceWarmPool claim attempt.
type DeviceWarmPoolOutcome string

// DeviceSuspendTrigger identifies what initiated a Device suspension.
type DeviceSuspendTrigger string

// Low-cardinality attribute values for Device telemetry.
const (
	DeviceStartKindCold      DeviceStartKind = "cold"
	DeviceStartKindWarmClaim DeviceStartKind = "warm_claim"
	DeviceStartKindWake      DeviceStartKind = "wake"
	DeviceStartKindResume    DeviceStartKind = "resume"

	DeviceOutcomeSuccess DeviceOutcome = "success"
	DeviceOutcomeFailure DeviceOutcome = "failure"

	DeviceWarmPoolStateDesired DeviceWarmPoolState = "desired"
	DeviceWarmPoolStateTotal   DeviceWarmPoolState = "total"
	DeviceWarmPoolStateReady   DeviceWarmPoolState = "ready"

	DeviceWarmPoolOutcomeHit    DeviceWarmPoolOutcome = "hit"
	DeviceWarmPoolOutcomeMiss   DeviceWarmPoolOutcome = "miss"
	DeviceWarmPoolOutcomeBypass DeviceWarmPoolOutcome = "bypass"
	DeviceWarmPoolOutcomeError  DeviceWarmPoolOutcome = "error"

	DeviceSuspendTriggerManual         DeviceSuspendTrigger = "manual"
	DeviceSuspendTriggerIdle           DeviceSuspendTrigger = "idle"
	DeviceSuspendTriggerMaxRunDuration DeviceSuspendTrigger = "max_run_duration"
)

var (
	deviceStartDurationBuckets = []float64{
		0.025,
		0.05,
		0.1,
		0.25,
		0.5,
		1,
		2,
		5,
		10,
		20,
		30,
		60,
		120,
		300,
	}
	devicePauseDurationBuckets = []float64{
		0.005,
		0.01,
		0.025,
		0.05,
		0.1,
		0.25,
		0.5,
		1,
		2.5,
		5,
	}
	deviceSuspendDurationBuckets = []float64{
		0.1,
		0.5,
		1,
		2.5,
		5,
		10,
		20,
		30,
		60,
		120,
	}
)

// DeviceSnapshot captures a point-in-time summary of a single Device for
// observable gauge aggregation.
type DeviceSnapshot struct {
	Phase        string
	Platform     string
	Driver       string
	CPULimit     float64
	CPURequest   float64
	MemoryLimit  int64
	MemoryReq    int64
	StorageLimit int64
}

// DeviceWarmPoolSnapshot captures a point-in-time summary of a DeviceWarmPool.
type DeviceWarmPoolSnapshot struct {
	Platform string
	Driver   string
	Desired  int64
	Total    int64
	Ready    int64
}

// DeviceRuntimeTelemetrySnapshot captures live in-Pod simulator telemetry
// (framebuffer FPS, cgroup memory usage, and GPU helper object counts).
type DeviceRuntimeTelemetrySnapshot struct {
	Platform        string
	Driver          string
	DisplayFPS      float64
	MemoryUsage     int64
	GPUTextureCount int64
	GPUSamplerCount int64
}

// DeviceMetrics holds OpenTelemetry instruments for Device and DeviceWarmPool
// controllers. All methods are nil-safe.
type DeviceMetrics struct {
	meter metric.Meter

	count            metric.Int64ObservableGauge
	cpuLimit         metric.Float64ObservableGauge
	cpuRequest       metric.Float64ObservableGauge
	memoryLimit      metric.Int64ObservableGauge
	memoryRequest    metric.Int64ObservableGauge
	storageLimit     metric.Int64ObservableGauge
	warmPoolReplicas metric.Int64ObservableGauge
	displayFPS       metric.Float64ObservableGauge
	memoryUsage      metric.Int64ObservableGauge
	gpuTextureCount  metric.Int64ObservableGauge
	gpuSamplerCount  metric.Int64ObservableGauge

	starts          metric.Int64Counter
	startDuration   metric.Float64Histogram
	pauseDuration   metric.Float64Histogram
	suspendDuration metric.Float64Histogram
	warmPoolClaims  metric.Int64Counter
}

// NewDeviceMetrics initializes OpenTelemetry instruments for Device telemetry.
func NewDeviceMetrics(meter metric.Meter) (*DeviceMetrics, error) {
	if meter == nil {
		meter = noop.NewMeterProvider().Meter(InstrumentationName)
	}

	inst := &DeviceMetrics{
		meter: meter,
	}

	var errs []error

	register := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	var err error

	inst.count, err = meter.Int64ObservableGauge(
		MetricDeviceCount,
		metric.WithDescription("Current number of Device resources by phase, platform, and driver"),
		metric.WithUnit("{device}"),
	)
	register(err)

	inst.cpuLimit, err = meter.Float64ObservableGauge(
		MetricDeviceCPULimit,
		metric.WithDescription("Aggregate CPU limits allocated to Devices"),
		metric.WithUnit("{core}"),
	)
	register(err)

	inst.cpuRequest, err = meter.Float64ObservableGauge(
		MetricDeviceCPURequest,
		metric.WithDescription("Aggregate CPU requests allocated to Devices"),
		metric.WithUnit("{core}"),
	)
	register(err)

	inst.memoryLimit, err = meter.Int64ObservableGauge(
		MetricDeviceMemoryLimit,
		metric.WithDescription("Aggregate memory limits allocated to Devices"),
		metric.WithUnit("By"),
	)
	register(err)

	inst.memoryRequest, err = meter.Int64ObservableGauge(
		MetricDeviceMemoryRequest,
		metric.WithDescription("Aggregate memory requests allocated to Devices"),
		metric.WithUnit("By"),
	)
	register(err)

	inst.storageLimit, err = meter.Int64ObservableGauge(
		MetricDeviceStorageLimit,
		metric.WithDescription("Aggregate writable state PVC storage requested by Devices"),
		metric.WithUnit("By"),
	)
	register(err)

	inst.warmPoolReplicas, err = meter.Int64ObservableGauge(
		MetricDeviceWarmPoolReplicas,
		metric.WithDescription("DeviceWarmPool replica counts by state, platform, and driver"),
		metric.WithUnit("{replica}"),
	)
	register(err)

	inst.displayFPS, err = meter.Float64ObservableGauge(
		MetricDeviceDisplayFPS,
		metric.WithDescription("Observed guest display frame rate from the simulator framebuffer ring"),
		metric.WithUnit("{frame}/s"),
	)
	register(err)

	inst.memoryUsage, err = meter.Int64ObservableGauge(
		MetricDeviceMemoryUsage,
		metric.WithDescription("Observed live cgroup memory usage of running Devices"),
		metric.WithUnit("By"),
	)
	register(err)

	inst.gpuTextureCount, err = meter.Int64ObservableGauge(
		MetricDeviceGPUTextureCount,
		metric.WithDescription("Active GPU textures tracked by the Device GPU helper"),
		metric.WithUnit("{texture}"),
	)
	register(err)

	inst.gpuSamplerCount, err = meter.Int64ObservableGauge(
		MetricDeviceGPUSamplerCount,
		metric.WithDescription("Active GPU samplers tracked by the Device GPU helper"),
		metric.WithUnit("{sampler}"),
	)
	register(err)

	inst.starts, err = meter.Int64Counter(
		MetricDeviceStarts,
		metric.WithDescription("Total Device start, wake, warm-claim, and resume attempts"),
		metric.WithUnit("{start}"),
	)
	register(err)

	inst.startDuration, err = meter.Float64Histogram(
		MetricDeviceStartDuration,
		metric.WithDescription("Duration from Device start/wake/resume request to Ready"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(deviceStartDurationBuckets...),
	)
	register(err)

	inst.pauseDuration, err = meter.Float64Histogram(
		MetricDevicePauseDuration,
		metric.WithDescription("Duration of Device pause/freeze transitions"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(devicePauseDurationBuckets...),
	)
	register(err)

	inst.suspendDuration, err = meter.Float64Histogram(
		MetricDeviceSuspendDuration,
		metric.WithDescription("Duration of Device suspend transitions"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(deviceSuspendDurationBuckets...),
	)
	register(err)

	inst.warmPoolClaims, err = meter.Int64Counter(
		MetricDeviceWarmPoolClaims,
		metric.WithDescription("Total DeviceWarmPool claim attempts by outcome and driver"),
		metric.WithUnit("{claim}"),
	)
	register(err)

	joinErr := errors.Join(errs...)
	if joinErr != nil {
		return nil, fmt.Errorf("register device metrics: %w", joinErr)
	}

	return inst, nil
}

// RegisterDeviceObserver registers an observable callback that aggregates
// Device and DeviceWarmPool snapshots from the controller cache.
func (m *DeviceMetrics) RegisterDeviceObserver(
	fn func(context.Context) ([]DeviceSnapshot, []DeviceWarmPoolSnapshot, error),
) (metric.Registration, error) {
	if m == nil || fn == nil {
		return nil, nil
	}

	reg, err := m.meter.RegisterCallback(
		func(ctx context.Context, observer metric.Observer) error {
			devices, pools, err := fn(ctx)
			if err != nil {
				return err
			}

			m.observeDeviceSnapshots(observer, devices)
			m.observeWarmPoolSnapshots(observer, pools)

			return nil
		},
		m.count,
		m.cpuLimit,
		m.cpuRequest,
		m.memoryLimit,
		m.memoryRequest,
		m.storageLimit,
		m.warmPoolReplicas,
	)
	if err != nil {
		return nil, fmt.Errorf("register device observer: %w", err)
	}

	return reg, nil
}

// RegisterRuntimeTelemetryObserver registers an observable callback for live
// guest FPS, memory usage, and GPU helper metrics.
func (m *DeviceMetrics) RegisterRuntimeTelemetryObserver(
	fn func(context.Context) ([]DeviceRuntimeTelemetrySnapshot, error),
) (metric.Registration, error) {
	if m == nil || fn == nil {
		return nil, nil
	}

	reg, err := m.meter.RegisterCallback(
		func(ctx context.Context, observer metric.Observer) error {
			samples, err := fn(ctx)
			if err != nil {
				return err
			}

			for _, s := range samples {
				attrs := metric.WithAttributes(
					AttrDevicePlatform.String(normalizeDeviceAttr(s.Platform)),
					AttrDeviceDriver.String(normalizeDeviceAttr(s.Driver)),
				)
				observer.ObserveFloat64(m.displayFPS, s.DisplayFPS, attrs)
				observer.ObserveInt64(m.memoryUsage, s.MemoryUsage, attrs)
				observer.ObserveInt64(m.gpuTextureCount, s.GPUTextureCount, attrs)
				observer.ObserveInt64(m.gpuSamplerCount, s.GPUSamplerCount, attrs)
			}

			return nil
		},
		m.displayFPS,
		m.memoryUsage,
		m.gpuTextureCount,
		m.gpuSamplerCount,
	)
	if err != nil {
		return nil, fmt.Errorf("register device runtime telemetry observer: %w", err)
	}

	return reg, nil
}

// RecordStart records a Device start, wake, warm-claim, or resume attempt.
func (m *DeviceMetrics) RecordStart(ctx context.Context, kind DeviceStartKind, driver string, outcome DeviceOutcome, errType string, duration time.Duration) {
	if m == nil {
		return
	}

	attrs := []attribute.KeyValue{
		AttrDeviceStartKind.String(normalizeDeviceAttr(string(kind))),
		AttrDeviceDriver.String(normalizeDeviceAttr(driver)),
		AttrDeviceOutcome.String(normalizeDeviceAttr(string(outcome))),
	}
	if errType != "" {
		attrs = append(attrs, AttrErrorType.String(errType))
	}

	opt := metric.WithAttributes(attrs...)
	m.starts.Add(ctx, 1, opt)
	m.startDuration.Record(ctx, duration.Seconds(), opt)
}

// RecordPause records a Device pause/freeze duration.
func (m *DeviceMetrics) RecordPause(ctx context.Context, driver string, outcome DeviceOutcome, duration time.Duration) {
	if m == nil {
		return
	}

	m.pauseDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(
		AttrDeviceDriver.String(normalizeDeviceAttr(driver)),
		AttrDeviceOutcome.String(normalizeDeviceAttr(string(outcome))),
	))
}

// RecordSuspend records a Device suspend duration.
func (m *DeviceMetrics) RecordSuspend(ctx context.Context, trigger DeviceSuspendTrigger, driver string, duration time.Duration) {
	if m == nil {
		return
	}

	m.suspendDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(
		AttrDeviceSuspendTrigger.String(normalizeDeviceAttr(string(trigger))),
		AttrDeviceDriver.String(normalizeDeviceAttr(driver)),
	))
}

// RecordWarmPoolClaim records a DeviceWarmPool claim outcome.
func (m *DeviceMetrics) RecordWarmPoolClaim(ctx context.Context, driver string, outcome DeviceWarmPoolOutcome) {
	if m == nil {
		return
	}

	m.warmPoolClaims.Add(ctx, 1, metric.WithAttributes(
		AttrDeviceDriver.String(normalizeDeviceAttr(driver)),
		AttrDeviceWarmPoolOutcome.String(normalizeDeviceAttr(string(outcome))),
	))
}

func (m *DeviceMetrics) observeDeviceSnapshots(observer metric.Observer, devices []DeviceSnapshot) {
	type deviceKey struct {
		phase    string
		platform string
		driver   string
	}

	type deviceAgg struct {
		count        int64
		cpuLimit     float64
		cpuRequest   float64
		memoryLimit  int64
		memoryReq    int64
		storageLimit int64
	}

	devAggs := make(map[deviceKey]*deviceAgg)
	for _, snap := range devices {
		key := deviceKey{
			phase:    normalizeDeviceAttr(snap.Phase),
			platform: normalizeDeviceAttr(snap.Platform),
			driver:   normalizeDeviceAttr(snap.Driver),
		}

		agg, ok := devAggs[key]
		if !ok {
			agg = &deviceAgg{}
			devAggs[key] = agg
		}

		agg.count++
		agg.cpuLimit += snap.CPULimit
		agg.cpuRequest += snap.CPURequest
		agg.memoryLimit += snap.MemoryLimit
		agg.memoryReq += snap.MemoryReq
		agg.storageLimit += snap.StorageLimit
	}

	for key, agg := range devAggs {
		attrs := metric.WithAttributes(
			AttrDevicePhase.String(key.phase),
			AttrDevicePlatform.String(key.platform),
			AttrDeviceDriver.String(key.driver),
		)
		observer.ObserveInt64(m.count, agg.count, attrs)
		observer.ObserveFloat64(m.cpuLimit, agg.cpuLimit, attrs)
		observer.ObserveFloat64(m.cpuRequest, agg.cpuRequest, attrs)
		observer.ObserveInt64(m.memoryLimit, agg.memoryLimit, attrs)
		observer.ObserveInt64(m.memoryRequest, agg.memoryReq, attrs)
		observer.ObserveInt64(m.storageLimit, agg.storageLimit, attrs)
	}
}

func (m *DeviceMetrics) observeWarmPoolSnapshots(observer metric.Observer, pools []DeviceWarmPoolSnapshot) {
	type poolKey struct {
		platform string
		driver   string
	}

	type poolAgg struct {
		desired int64
		total   int64
		ready   int64
	}

	poolAggs := make(map[poolKey]*poolAgg)
	for _, snap := range pools {
		key := poolKey{
			platform: normalizeDeviceAttr(snap.Platform),
			driver:   normalizeDeviceAttr(snap.Driver),
		}

		agg, ok := poolAggs[key]
		if !ok {
			agg = &poolAgg{}
			poolAggs[key] = agg
		}

		agg.desired += snap.Desired
		agg.total += snap.Total
		agg.ready += snap.Ready
	}

	for key, agg := range poolAggs {
		base := []attribute.KeyValue{
			AttrDevicePlatform.String(key.platform),
			AttrDeviceDriver.String(key.driver),
		}
		observer.ObserveInt64(m.warmPoolReplicas, agg.desired, metric.WithAttributes(append(base, AttrDeviceWarmPoolState.String(string(DeviceWarmPoolStateDesired)))...))
		observer.ObserveInt64(m.warmPoolReplicas, agg.total, metric.WithAttributes(append(base, AttrDeviceWarmPoolState.String(string(DeviceWarmPoolStateTotal)))...))
		observer.ObserveInt64(m.warmPoolReplicas, agg.ready, metric.WithAttributes(append(base, AttrDeviceWarmPoolState.String(string(DeviceWarmPoolStateReady)))...))
	}
}

func normalizeDeviceAttr(v string) string {
	if v == "" {
		return "unknown"
	}

	return v
}
