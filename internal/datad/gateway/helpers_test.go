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

package gateway_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func collectGatewayMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()

	var rm metricdata.ResourceMetrics

	require.NoError(t, reader.Collect(context.Background(), &rm))

	out := make(map[string]metricdata.Metrics)

	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}

	return out
}

func findGWInt64DP(
	t *testing.T,
	dps []metricdata.DataPoint[int64],
	want ...attribute.KeyValue,
) (metricdata.DataPoint[int64], bool) {
	t.Helper()

	wantSet := attribute.NewSet(want...)
	for _, dp := range dps {
		if dp.Attributes.Equals(&wantSet) {
			return dp, true
		}
	}

	return metricdata.DataPoint[int64]{}, false
}

func findGWHistDP(
	t *testing.T,
	dps []metricdata.HistogramDataPoint[float64],
	want ...attribute.KeyValue,
) (metricdata.HistogramDataPoint[float64], bool) {
	t.Helper()

	wantSet := attribute.NewSet(want...)
	for _, dp := range dps {
		if dp.Attributes.Equals(&wantSet) {
			return dp, true
		}
	}

	return metricdata.HistogramDataPoint[float64]{}, false
}
