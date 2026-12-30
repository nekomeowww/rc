//go:build !windows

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

package csiserver

import (
	"context"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestLogCalls(t *testing.T) {
	t.Parallel()

	capture := func(verbosity int) (logr.Logger, *[]string) {
		var lines []string

		return funcr.New(func(prefix, args string) {
			lines = append(lines, prefix+" "+args)
		}, funcr.Options{Verbosity: verbosity}), &lines
	}

	publish := &grpc.UnaryServerInfo{FullMethod: "/csi.v1.Node/NodePublishVolume"}
	req := &csi.NodePublishVolumeRequest{VolumeId: testVolumeID, TargetPath: "/target", Secrets: map[string]string{"token": "s3cr3t"}}

	t.Run("logs a publish with its volume and target, never its secrets", func(t *testing.T) {
		t.Parallel()

		log, lines := capture(0)

		_, err := logCalls(log)(t.Context(), req, publish, func(context.Context, any) (any, error) {
			return &csi.NodePublishVolumeResponse{}, nil
		})
		require.NoError(t, err)

		require.Len(t, *lines, 1)
		assert.Contains(t, (*lines)[0], `"volumeID"="csi-0123"`)
		assert.Contains(t, (*lines)[0], `"targetPath"="/target"`)
		assert.Contains(t, (*lines)[0], `"code"="OK"`)
		assert.NotContains(t, (*lines)[0], "s3cr3t")
	})

	t.Run("logs a failure with its code and returns the error unchanged", func(t *testing.T) {
		t.Parallel()

		log, lines := capture(0)
		failure := status.Error(codes.FailedPrecondition, "mounts remain")

		_, err := logCalls(log)(t.Context(), req, publish, func(context.Context, any) (any, error) {
			return nil, failure
		})
		require.ErrorIs(t, err, failure)

		require.Len(t, *lines, 1)
		assert.Contains(t, (*lines)[0], `"code"="FailedPrecondition"`)
	})

	t.Run("logs probes only at V(4)", func(t *testing.T) {
		t.Parallel()

		probe := &grpc.UnaryServerInfo{FullMethod: "/csi.v1.Identity/Probe"}
		handler := func(context.Context, any) (any, error) { return &csi.ProbeResponse{}, nil }

		quiet, quietLines := capture(0)
		_, err := logCalls(quiet)(t.Context(), &csi.ProbeRequest{}, probe, handler)
		require.NoError(t, err)
		assert.Empty(t, *quietLines)

		verbose, verboseLines := capture(4)
		_, err = logCalls(verbose)(t.Context(), &csi.ProbeRequest{}, probe, handler)
		require.NoError(t, err)
		assert.Len(t, *verboseLines, 1)
	})
}
