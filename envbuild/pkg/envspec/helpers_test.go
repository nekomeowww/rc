package envspec_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

const (
	testPixiLock       = "pixi.lock"
	testNodeTool       = "node"
	testEnvFoo         = "FOO"
	testPixiManifest   = "[workspace]\n"
	testPixiLockBody   = "version: 6\n"
	testEtcPasswd      = "/etc/passwd"
	testModelsOverlay  = "models"
	testModelsImageRef = "registry.example.com/models:v1"
	testPixiName       = "pixi"
	testGoFeatureRef   = "registry.example.com/features/go:1"
	testEnvBar         = "bar"
	testOverlayName    = "overlays[0].name"
	testOverlayMount   = "overlays[0].mountPath"
)

// minimalSpec returns the smallest valid EnvSpec, for tests to break one field of.
func minimalSpec() *envspec.EnvSpec {
	return &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:   envspec.OSLinux,
			Arch: envspec.ArchAMD64,
		},
		Base: envspec.BaseSpec{
			Preset: envspec.DefaultBasePreset,
		},
	}
}

// fieldErrors flattens the FieldErrors joined into err.
func fieldErrors(err error) []*envspec.FieldError {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs := joined.Unwrap()
		out := make([]*envspec.FieldError, 0, len(errs))
		for _, e := range errs {
			out = append(out, fieldErrors(e)...)
		}
		return out
	}

	if fe, ok := errors.AsType[*envspec.FieldError](err); ok {
		return []*envspec.FieldError{
			fe,
		}
	}

	return nil
}

// requireFieldError asserts that err holds a FieldError at path for rule.
func requireFieldError(t *testing.T, err error, path string, rule envspec.Rule) {
	t.Helper()

	require.Error(t, err)
	for _, fe := range fieldErrors(err) {
		if fe.Path == path && fe.Rule == rule {
			assert.Contains(t, err.Error(), path+": ")
			return
		}
	}
	t.Fatalf("no %s error at %s in:\n%v", rule, path, err)
}
