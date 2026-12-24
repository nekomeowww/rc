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

// Package repotest holds test fixtures shared by the Repository and Worktree
// controller tests: an indexed fake client, a Kube over it, and envtest setup.
package repotest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/nekomeowww/rc/internal/controllers/repositories/repoindex"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// RunnerImage is the runner image every test controller uses.
const RunnerImage = "runner:test"

// FakeBuilder returns a fake client builder with every rc status subresource
// and every repoindex index registered.
func FakeBuilder(tb testing.TB, objs ...client.Object) *fake.ClientBuilder {
	tb.Helper()

	builder := k8stest.NewFakeClientBuilder(tb, objs...)
	require.NoError(tb, repoindex.Register(context.Background(), &builderIndexer{builder: builder}))

	return builder
}

// Kube returns a Kube that reads both the cache and the API server through c.
func Kube(c client.Client) *reconcilex.Kube {
	return reconcilex.NewKube(c, reconcilex.WithLiveReader(c), reconcilex.WithScheme(c.Scheme()))
}

// SplitKube returns a Kube that reads the cache through cached and the API
// server through live, so a test can count each side.
func SplitKube(cached client.Client, live client.Reader) *reconcilex.Kube {
	return reconcilex.NewKube(cached, reconcilex.WithLiveReader(live), reconcilex.WithScheme(cached.Scheme()))
}

type builderIndexer struct {
	builder *fake.ClientBuilder
}

func (b *builderIndexer) IndexField(_ context.Context, obj client.Object, field string, extract client.IndexerFunc) error {
	b.builder.WithIndex(obj, field, extract)
	return nil
}

// StartEnvironment starts envtest with the rc CRDs. Stop it with
// Environment.Stop.
func StartEnvironment() (*envtest.Environment, *rest.Config, error) {
	root := repositoryRoot()
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join(root, "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}

	if dir := firstBinaryDir(filepath.Join(root, "bin", "k8s")); dir != "" && os.Getenv("KUBEBUILDER_ASSETS") == "" {
		env.BinaryAssetsDirectory = dir
	}

	cfg, err := env.Start()
	if err != nil {
		return nil, nil, fmt.Errorf("start envtest: %w", err)
	}

	return env, cfg, nil
}

func repositoryRoot() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("repotest: no caller information")
	}

	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..")
}

// firstBinaryDir finds the envtest binaries installed by make setup-envtest,
// so tests also run from an IDE without KUBEBUILDER_ASSETS.
func firstBinaryDir(base string) string {
	entries, err := os.ReadDir(base)
	if err != nil {
		return ""
	}

	for _, entry := range entries {
		if entry.IsDir() {
			return filepath.Join(base, entry.Name())
		}
	}

	return ""
}
