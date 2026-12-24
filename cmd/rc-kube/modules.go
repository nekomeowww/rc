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

package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/nekomeowww/rc/internal/common/podlayout"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/module"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/output"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

type modulesOptions struct {
	probe             bool
	socketPath        string
	runtimeDefinition string
	blockDevices      []string
	spiffeDir         string
	output            output.Options
}

// probeReport is the result of rc-kube modules --probe.
type probeReport struct {
	Probes []module.ProbeResult  `json:"probes"`
	Claims []module.ClaimVerdict `json:"claims,omitempty"`
}

// newModulesCommand returns the rc-kube modules subcommand.
func newModulesCommand() *cobra.Command {
	var opts modulesOptions

	cmd := &cobra.Command{
		Use:   "modules [--probe]",
		Short: "List the Modules of this container, or report what this Pod provides",
		Long: `Without --probe, print the Module table of the rc-kube serve that owns
--socket: every Module with its container, whether it is required, its state,
the reason, and since when.

With --probe, run every read-only Probe and print what it observed and which
RuntimeDefinition capability paths it confirms or contradicts.

With --runtime-definition, also compare the claims in FILE with the Probe
results and print one verdict per claim. FILE is JSON or YAML holding either a
Runtime Definition (pod and capabilities, as in RuntimeDefinition spec) or a
Resolved Runtime (status.runtime of a Workspace, with its features).

The report changes nothing and fails nothing: the command exits 0 whatever
the Probes find. Only invalid flags or an unreadable FILE make it fail.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runModules(cmd, opts)
		},
	}

	cmd.Flags().BoolVar(&opts.probe, "probe", false, "Run the Probes without starting anything")
	cmd.Flags().StringVar(&opts.socketPath, "socket", podlayout.Current().Endpoint, "Local Unix socket or Windows named pipe of rc-kube serve")
	cmd.Flags().StringVar(&opts.runtimeDefinition, "runtime-definition", "", "Compare the claims of a Runtime Definition or Resolved Runtime file with the Probe results")
	cmd.Flags().StringArrayVar(&opts.blockDevices, "block-device", nil, "Block device path the block Probe checks (repeatable; default: every block device under /dev)")
	cmd.Flags().StringVar(&opts.spiffeDir, "spiffe-dir", "", "Directory of the SPIFFE Workload API socket or PodCertificate credentials (default "+strconv.Quote(providerspiffe.DefaultSocketDir)+")")
	opts.output.AddFlags(cmd, false)

	return cmd
}

func runModules(cmd *cobra.Command, opts modulesOptions) error {
	err := opts.output.Validate(false)
	if err != nil {
		return err
	}

	if !opts.probe {
		if opts.runtimeDefinition != "" || len(opts.blockDevices) > 0 || opts.spiffeDir != "" {
			return errors.New("--runtime-definition, --block-device, and --spiffe-dir need --probe")
		}

		report, err := rcsupervisor.NewClient(opts.socketPath).Modules(cmd.Context())
		if err != nil {
			return fmt.Errorf("list Modules: %w", err)
		}

		return opts.output.PrintValue(cmd.OutOrStdout(), report, moduleTable(report, time.Now()))
	}

	var claims []module.Claim

	if opts.runtimeDefinition != "" {
		claims, err = readClaims(opts.runtimeDefinition)
		if err != nil {
			return err
		}
	}

	probeOpts := []module.ProbeOption{module.WithBlockDevices(opts.blockDevices...)}
	if opts.spiffeDir != "" {
		probeOpts = append(probeOpts, module.WithSPIFFEDir(opts.spiffeDir))
	}

	results := module.RunProbes(cmd.Context(), module.NewHost(), module.NewProbes(probeOpts...))
	report := probeReport{Probes: results}

	if opts.runtimeDefinition != "" {
		report.Claims = module.CompareClaims(claims, results)
	}

	return writeProbeReport(cmd.OutOrStdout(), opts.output, report)
}

// runtimeClaimsDocument accepts both a Runtime Definition and a Resolved
// Runtime: the first has pod and capabilities, the second has features.
type runtimeClaimsDocument struct {
	runtimedef.Definition

	Features []runtimedef.EnabledFeature `json:"features,omitempty"`
}

func readClaims(path string) ([]module.Claim, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read runtime definition: %w", err)
	}

	var doc runtimeClaimsDocument

	err = yaml.Unmarshal(data, &doc)
	if err != nil {
		return nil, fmt.Errorf("decode runtime definition %s: %w", path, err)
	}

	if doc.Capabilities == nil && len(doc.Features) == 0 {
		return nil, fmt.Errorf("%s holds neither capabilities nor features", path)
	}

	claims := slices.Concat(module.ListDefinitionClaims(&doc.Definition), module.ListFeatureClaims(doc.Features))
	slices.Sort(claims)

	return slices.Compact(claims), nil
}

func writeProbeReport(writer io.Writer, opts output.Options, report probeReport) error {
	err := opts.PrintValue(writer, report, probeTable(report.Probes))
	if err != nil || opts.Format == output.FormatJSON || opts.Format == output.FormatYAML || len(report.Claims) == 0 {
		return err
	}

	_, err = io.WriteString(writer, "\n")
	if err != nil {
		return fmt.Errorf("write probe report: %w", err)
	}

	return opts.PrintValue(writer, report, claimTable(report.Claims))
}

// messageColumn names the free-text column of every table.
const messageColumn = "MESSAGE"

func moduleTable(report podmanifest.ModuleReport, now time.Time) output.Table {
	return output.Table{
		Columns: []output.Column{
			{Name: "NAME"},
			{Name: "CONTAINER"},
			{Name: "REQUIRED"},
			{Name: "STATE"},
			{Name: "REASON"},
			{Name: "SINCE"},
			{Name: messageColumn, Flexible: true, MaxWidth: 80},
		},
		Rows: lo.Map(report.Modules, func(status podmanifest.ModuleStatus, _ int) []any {
			return []any{
				status.Name,
				status.Container,
				lo.Ternary(status.Required, "yes", "no"),
				status.State,
				status.Reason,
				now.Sub(status.Since).Round(time.Second).String(),
				status.Message,
			}
		}),
	}
}

func probeTable(results []module.ProbeResult) output.Table {
	return output.Table{
		Columns: []output.Column{
			{Name: "PROBE"},
			{Name: "STATUS"},
			{Name: "REASON"},
			{Name: "CONFIRMS", Flexible: true},
			{Name: "CONTRADICTS", Flexible: true},
			{Name: "FACTS", Flexible: true, MaxWidth: 60},
			{Name: messageColumn, Flexible: true, MaxWidth: 60},
		},
		Rows: lo.Map(results, func(result module.ProbeResult, _ int) []any {
			return []any{
				result.Name,
				result.Status,
				result.Reason,
				joinClaims(result.Confirms()),
				joinClaims(result.Contradicts()),
				summarizeFacts(result.Facts),
				result.Message,
			}
		}),
	}
}

func claimTable(verdicts []module.ClaimVerdict) output.Table {
	return output.Table{
		Columns: []output.Column{
			{Name: "CLAIM"},
			{Name: "VERDICT"},
			{Name: "PROBES"},
			{Name: messageColumn, Flexible: true, MaxWidth: 80},
		},
		Rows: lo.Map(verdicts, func(verdict module.ClaimVerdict, _ int) []any {
			probes := lo.Map(verdict.Probes, func(name module.ProbeName, _ int) string { return string(name) })

			return []any{
				verdict.Claim,
				verdict.Verdict,
				strings.Join(probes, ","),
				verdict.Message,
			}
		}),
	}
}

func joinClaims(claims []module.Claim) string {
	return strings.Join(lo.Map(claims, func(claim module.Claim, _ int) string { return string(claim) }), ",")
}

// summarizeFacts renders facts on one line: flags, then sorted attributes,
// then the instance count. -o json or -o yaml shows them in full.
func summarizeFacts(facts module.Facts) string {
	parts := slices.Clone(facts.Flags)
	for _, key := range slices.Sorted(maps.Keys(facts.Attributes)) {
		parts = append(parts, key+"="+facts.Attributes[key])
	}

	if len(facts.Instances) > 0 {
		parts = append(parts, "instances="+strconv.Itoa(len(facts.Instances)))
	}

	return strings.Join(parts, " ")
}
