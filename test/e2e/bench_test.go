//go:build e2e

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

package e2e

import (
	"context"
	"fmt"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/nekomeowww/rc/test/utils"
	"github.com/nekomeowww/rc/test/utils/bench"
)

// benchNamespace holds the lifecycle benchmark Workspaces.
const benchNamespace = "rc-bench"

// The lifecycle benchmark runs only with RC_BENCH=1 and the "bench" label,
// as "make bench-e2e-kind" does, so the ordinary e2e suite is unaffected.
var _ = Describe("Workspace lifecycle benchmark", Label("bench"), Ordered, ContinueOnFailure, func() {
	var (
		runner *bench.Bench
		cancel context.CancelFunc
	)

	BeforeAll(func() {
		if os.Getenv("RC_BENCH") != "1" {
			Skip("set RC_BENCH=1 to run the lifecycle benchmark")
		}

		cfg, err := bench.ConfigFromEnv("kind", benchNamespace)
		Expect(err).NotTo(HaveOccurred())
		Expect(utils.CreateNamespace(benchNamespace)).To(Succeed())

		restConfig, err := ctrl.GetConfig()
		Expect(err).NotTo(HaveOccurred())

		var ctx context.Context

		ctx, cancel = context.WithCancel(context.Background())

		runner, err = bench.New(ctx, restConfig, cfg)
		Expect(err).NotTo(HaveOccurred())
		projectDir, err := utils.GetProjectDir()
		Expect(err).NotTo(HaveOccurred())
		runner.SetRevision(bench.DetectRevision(projectDir))

		By("restarting the manager with metrics the benchmark can scrape")
		Expect(runner.PrepareManager(ctx)).To(Succeed())
	})

	AfterAll(func() {
		if runner != nil {
			jsonPath, markdownPath, err := runner.Report().WriteFiles(benchOutputDir())
			Expect(err).NotTo(HaveOccurred())

			_, _ = fmt.Fprintf(GinkgoWriter, "Benchmark results: %s, %s\n%s\n", jsonPath, markdownPath, runner.Report().Markdown())
		}

		if cancel != nil {
			cancel()
		}

		if !skipCleanup() {
			_, _ = utils.Kubectl("delete", "workspaces", "--all", "-n", benchNamespace, "--timeout=3m")
			_, _ = utils.Kubectl("delete", "ns", benchNamespace, "--ignore-not-found", "--timeout=3m")
		}
	})

	AfterEach(func() {
		if CurrentSpecReport().Failed() {
			utils.DumpNamespaceDiagnostics(namespace, benchNamespace)
		}
	})

	It("measures one Workspace through sequential lifecycles", func(ctx SpecContext) {
		result, err := runner.RunLifecycle(ctx, "sequential", "seq", 1, benchWorkload, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Violations).To(BeEmpty())
	})

	It("measures concurrent Workspaces through lifecycles", func(ctx SpecContext) {
		cfg, err := bench.ConfigFromEnv("kind", benchNamespace)
		Expect(err).NotTo(HaveOccurred())
		result, err := runner.RunLifecycle(ctx, "concurrent", "con", cfg.Concurrency, benchWorkload, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Violations).To(BeEmpty())
	})

	It("measures Ready Workspaces in steady state", func(ctx SpecContext) {
		cfg, err := bench.ConfigFromEnv("kind", benchNamespace)
		Expect(err).NotTo(HaveOccurred())
		result, err := runner.RunSteadyState(ctx, "steady", "steady", cfg.SteadyCount, benchWorkload, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Violations).To(BeEmpty())
	})

	for index, scenario := range bench.RaceScenarios() {
		It("keeps its invariants when Workspaces "+scenario.Name, func(ctx SpecContext) {
			cfg, err := bench.ConfigFromEnv("kind", benchNamespace)
			Expect(err).NotTo(HaveOccurred())
			result, err := runner.RunScenario(ctx, "race: "+scenario.Name, fmt.Sprintf("race%d", index),
				cfg.Concurrency, cfg.RaceRounds, scenario, benchWorkload, nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Violations).To(BeEmpty())
		})
	}

	// TODO(bench-worktree-mounts): add a variant whose Workspaces mount a
	// Worktree. The e2e runner image has no git, so a Repository checkout Job
	// cannot run, and the suite has no in-cluster Git remote. Add both when a
	// ticket needs Worktree-mount numbers on Kind.
})

func benchWorkload(name string) string {
	return utils.WorkspaceManifest(benchNamespace, name, runnerImage, workspaceStorageClass, "")
}

func benchOutputDir() string {
	if dir := os.Getenv("BENCH_OUTPUT_DIR"); dir != "" {
		return dir
	}

	dir, err := utils.GetProjectDir()
	Expect(err).NotTo(HaveOccurred())

	return dir + "/bin/bench/kind"
}
