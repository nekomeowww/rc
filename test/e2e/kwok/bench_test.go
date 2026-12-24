//go:build e2e_kwok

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

package kwok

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
// as "make bench-e2e-kwok" does, so the ordinary kwok suite is unaffected.
var _ = Describe("Workspace lifecycle benchmark", Label("bench"), Ordered, ContinueOnFailure, func() {
	var (
		runner *bench.Bench
		cancel context.CancelFunc
	)

	BeforeAll(func() {
		if os.Getenv("RC_BENCH") != "1" {
			Skip("set RC_BENCH=1 to run the lifecycle benchmark")
		}

		cfg, err := bench.ConfigFromEnv("kwok", benchNamespace)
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
			utils.DumpNamespaceDiagnostics(managerNamespace, benchNamespace)
		}
	})

	It("measures one Workspace through sequential lifecycles", func(ctx SpecContext) {
		result, err := runner.RunLifecycle(ctx, "sequential", "seq", 1, benchWorkload, recycleVolumes)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Violations).To(BeEmpty())
	})

	It("measures concurrent Workspaces through lifecycles", func(ctx SpecContext) {
		cfg, err := bench.ConfigFromEnv("kwok", benchNamespace)
		Expect(err).NotTo(HaveOccurred())
		result, err := runner.RunLifecycle(ctx, "concurrent", "con", cfg.Concurrency, benchWorkload, recycleVolumes)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Violations).To(BeEmpty())
	})

	It("measures Ready Workspaces in steady state", func(ctx SpecContext) {
		cfg, err := bench.ConfigFromEnv("kwok", benchNamespace)
		Expect(err).NotTo(HaveOccurred())
		result, err := runner.RunSteadyState(ctx, "steady", "steady", cfg.SteadyCount, benchWorkload, recycleVolumes)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Violations).To(BeEmpty())
	})

	for index, scenario := range bench.RaceScenarios() {
		It("keeps its invariants when Workspaces "+scenario.Name, func(ctx SpecContext) {
			cfg, err := bench.ConfigFromEnv("kwok", benchNamespace)
			Expect(err).NotTo(HaveOccurred())
			result, err := runner.RunScenario(ctx, "race: "+scenario.Name, fmt.Sprintf("race%d", index),
				cfg.Concurrency, cfg.RaceRounds, scenario, benchWorkload, recycleVolumes)
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Violations).To(BeEmpty())
		})
	}

	// NOTICE: there is no Worktree-mount variant on kwok. A Repository sync
	// Job runs git in a real container on the Kind Node, and a Worktree is a
	// CSI clone of the Repository volume, so its PersistentVolume is pinned to
	// the Kind Node; a runtime Pod on a kwok fake Node cannot mount it. The
	// Kind benchmark (make bench-e2e-kind) is where mounts can be measured.
})

func benchWorkload(name string) string {
	return utils.WorkspaceManifest(benchNamespace, name, fakeImage, storageClassName, placement)
}

// recycleVolumes makes the suite's static PersistentVolumes available again
// after their claims are deleted. They use the Retain reclaim policy, so a
// Released volume keeps its old claimRef until it is cleared.
func recycleVolumes(_ context.Context) error {
	output, err := utils.Kubectl("get", "pv", "-l", "e2e.example.com/kwok=true",
		"-o", `jsonpath={range .items[?(@.status.phase=="Released")]}{.metadata.name}{"\n"}{end}`)
	if err != nil {
		return err
	}

	for _, name := range utils.GetNonEmptyLines(output) {
		_, err = utils.Kubectl("patch", "pv", name, "--type=merge", "-p", `{"spec":{"claimRef":null}}`)
		if err != nil {
			return err
		}
	}

	return nil
}

func benchOutputDir() string {
	if dir := os.Getenv("BENCH_OUTPUT_DIR"); dir != "" {
		return dir
	}

	dir, err := utils.GetProjectDir()
	Expect(err).NotTo(HaveOccurred())

	return dir + "/bin/bench/kwok"
}
