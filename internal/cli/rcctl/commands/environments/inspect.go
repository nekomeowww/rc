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

package environments

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/duration"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/cli/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/cli/rcctl/command"
	"github.com/nekomeowww/rc/internal/cli/rcctl/kubeconfig"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

// genericBuiltReasons are the reasons of the Built condition that only
// repeat the build's phase.
var genericBuiltReasons = []string{
	workspacesv1alpha1.EnvironmentReasonBuilding,
	workspacesv1alpha1.EnvironmentReasonBuildFailed,
	workspacesv1alpha1.EnvironmentReasonBuildSucceeded,
}

// shortDigestLength is how many hex digits of an EnvSpec digest the tables
// show, as many as `git log --oneline` shows of a commit.
const shortDigestLength = 12

func newListCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	return command.NewListCommand(kubeconfigFlags, "List WorkspaceEnvironments in the current namespace", listEnvironments)
}

// listEnvironments prints the environments in namespace, sorted by name.
func listEnvironments(ctx context.Context, w io.Writer, kube client.Client, namespace string, options clioutput.Options) error {
	list := new(workspacesv1alpha1.WorkspaceEnvironmentList)

	err := kube.List(ctx, list, client.InNamespace(namespace))
	if err != nil {
		return fmt.Errorf("list WorkspaceEnvironments: %w", err)
	}

	slices.SortFunc(list.Items, func(left, right workspacesv1alpha1.WorkspaceEnvironment) int {
		return strings.Compare(left.Name, right.Name)
	})

	return options.PrintList(w, list, kube.Scheme(), environmentListTable(list.Items, time.Now()))
}

func environmentListTable(environments []workspacesv1alpha1.WorkspaceEnvironment, now time.Time) clioutput.Table {
	rows := make([][]any, 0, len(environments))

	for _, environment := range environments {
		age := "<unknown>"
		if !environment.CreationTimestamp.IsZero() {
			age = duration.HumanDuration(now.Sub(environment.CreationTimestamp.Time))
		}

		rows = append(rows, []any{
			environment.Name,
			environmentScope(&environment),
			revisionOrDash(environment.Status.CurrentRevision),
			readySummary(&environment),
			buildSummary(&environment),
			clioutput.ValueOrDash(environment.Status.CurrentImage),
			age,
		})
	}

	return clioutput.Table{
		Columns: []clioutput.Column{
			{Name: "NAME", MaxWidth: 32},
			{Name: "SCOPE"},
			{Name: "REVISION"},
			{Name: "READY", MaxWidth: 32},
			{Name: "BUILD", MaxWidth: 32},
			{Name: "IMAGE", MaxWidth: 40, Flexible: true, Wide: true},
			{Name: "AGE"},
		},
		Rows: rows,
	}
}

func newGetCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(clioutput.Options)
	cmd := &cobra.Command{
		Use:   "get NAME",
		Short: "Show a WorkspaceEnvironment, its revisions, and its latest build",
		Long: "Show a WorkspaceEnvironment: its scope, image, revisions with their EnvSpec digests and caches, " +
			"the activation of the current revision, and the latest build with the step that failed it. " +
			"It also says how many Workspaces pin an older revision; new Workspaces get the current one.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			err := options.Validate(false)
			if err != nil {
				return err
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return writeEnvironment(cmd.Context(), cmd.OutOrStdout(), clusterClient.Kube, client.ObjectKey{Name: args[0], Namespace: namespace}, *options)
		},
	}
	options.AddFlags(cmd, false)

	return cmd
}

// writeEnvironment prints the environment at key: its details, a table of
// its revisions with the Workspaces that pin each, and a hint when some
// Workspaces pin an older revision. Structured output is the object alone.
func writeEnvironment(ctx context.Context, w io.Writer, kube client.Client, key client.ObjectKey, options clioutput.Options) error {
	environment := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := kube.Get(ctx, key, environment)
	if err != nil {
		return fmt.Errorf("get WorkspaceEnvironment %q: %w", key.Name, err)
	}

	if options.Format == clioutput.FormatJSON || options.Format == clioutput.FormatYAML {
		return options.PrintDetails(w, environment, kube.Scheme(), nil)
	}

	pinned, err := countPinnedWorkspaces(ctx, kube, environment)
	if err != nil {
		return err
	}

	err = options.PrintDetails(w, environment, kube.Scheme(), environmentDetailFields(environment))
	if err != nil {
		return err
	}

	if len(environment.Status.Revisions) > 0 {
		_, err := fmt.Fprintln(w)
		if err != nil {
			return fmt.Errorf("fprintln: %w", err)
		}

		err = options.PrintValue(w, environment.Status.Revisions, revisionTable(environment, pinned))
		if err != nil {
			return err
		}
	}

	older := lo.Sum(lo.MapToSlice(pinned, func(revision int64, count int) int {
		return lo.Ternary(revision < environment.Status.CurrentRevision, count, 0)
	}))
	if older == 0 {
		return nil
	}

	_, err = fmt.Fprintf(w, "\n%d %s pin an older revision; new Workspaces get revision %d.\n",
		older, lo.Ternary(older == 1, "Workspace", "Workspaces"), environment.Status.CurrentRevision)
	if err != nil {
		return fmt.Errorf("fprintf: %w", err)
	}

	return nil
}

// countPinnedWorkspaces counts the Workspaces in the environment's namespace
// by the revision of the environment they pin. A caller that may not list
// Workspaces gets no counts rather than an error.
func countPinnedWorkspaces(ctx context.Context, kube client.Client, environment *workspacesv1alpha1.WorkspaceEnvironment) (map[int64]int, error) {
	workspaces := new(workspacesv1alpha1.WorkspaceList)

	err := kube.List(ctx, workspaces, client.InNamespace(environment.Namespace))
	if err != nil {
		if apierrors.IsForbidden(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("list Workspaces: %w", err)
	}

	pinned := map[int64]int{}

	for _, workspace := range workspaces.Items {
		for _, pin := range workspace.Status.Environments {
			if pin.Name == environment.Name {
				pinned[pin.Revision]++
			}
		}
	}

	return pinned, nil
}

func environmentDetailFields(environment *workspacesv1alpha1.WorkspaceEnvironment) []clioutput.Field {
	envSpec := ""
	if environment.Spec.EnvSpec != nil {
		envSpec = environment.Spec.EnvSpec.ConfigMapRef.Name + "/" + environment.Spec.EnvSpec.ConfigMapRef.Key
	}

	distribution := ""
	if environment.Spec.Distribution != nil && environment.Spec.Distribution.Image != nil {
		distribution = environment.Spec.Distribution.Image.Repository
	}

	failedStep := ""
	podName := ""

	buildMessage := ""
	if built := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt); built != nil && built.Status == metav1.ConditionFalse && built.Reason != workspacesv1alpha1.EnvironmentReasonBuilding {
		buildMessage = built.Message
	}

	if build := environment.Status.Build; build != nil {
		failedStep = build.FailedStep
		podName = build.PodName
	}

	return []clioutput.Field{
		{
			Name:  "Name",
			Value: environment.Name,
		},
		{
			Name:  "Namespace",
			Value: environment.Namespace,
		},
		{
			Name:  "Created",
			Value: clioutput.Timestamp(environment.CreationTimestamp),
		},
		{
			Name:  "Ready",
			Value: readySummary(environment),
		},
		{
			Name:  "Scope",
			Value: environmentScope(environment),
		},
		{
			Name:  "OS",
			Value: clioutput.ValueOrDash(string(environment.Spec.OS)),
		},
		{
			Name:  "Image",
			Value: clioutput.ValueOrDash(environment.Spec.Image),
		},
		{
			Name:  "Storage",
			Value: fmt.Sprintf("class=%s, size=%s", clioutput.ValueOrDash(environment.Spec.Storage.StorageClassName), environment.Spec.Storage.Size.String()),
		},
		{
			Name:  "EnvSpec",
			Value: clioutput.ValueOrDash(envSpec),
		},
		{
			Name:  "Distribution",
			Value: clioutput.ValueOrDash(distribution),
		},
		{
			Name:  "Current revision",
			Value: revisionOrDash(environment.Status.CurrentRevision),
		},
		{
			Name:  "Current image",
			Value: clioutput.ValueOrDash(environment.Status.CurrentImage),
		},
		{
			Name:  "Current volume",
			Value: clioutput.ValueOrDash(environment.Status.CurrentVolumeClaimName),
		},
		{
			Name:  "Activation",
			Value: activationSummary(environment.Status.Activation),
		},
		{
			Name:  "Build",
			Value: buildSummary(environment),
		},
		{
			Name:  "Build message",
			Value: clioutput.ValueOrDash(buildMessage),
		},
		{
			Name:  "Build Pod",
			Value: clioutput.ValueOrDash(podName),
		},
		{
			Name:  "Failed step",
			Value: clioutput.ValueOrDash(failedStep),
		},
		{
			Name:  "Build steps",
			Value: buildStepsSummary(environment.Status.Build),
		},
		{
			Name:  "Conditions",
			Value: clioutput.Conditions(environment.Status.Conditions),
		},
	}
}

func revisionTable(environment *workspacesv1alpha1.WorkspaceEnvironment, pinned map[int64]int) clioutput.Table {
	rows := make([][]any, 0, len(environment.Status.Revisions))

	for _, revision := range environment.Status.Revisions {
		labels := make([]string, 0, 2)
		if revision.Revision == environment.Status.CurrentRevision {
			labels = append(labels, "current")
		}

		if isBlankRevision(revision) {
			labels = append(labels, "blank")
		}

		number := strconv.FormatInt(revision.Revision, 10)
		if len(labels) > 0 {
			number += " (" + strings.Join(labels, ", ") + ")"
		}

		rows = append(rows, []any{
			number,
			clioutput.ValueOrDash(shortDigest(revision.EnvSpecDigest)),
			clioutput.ValueOrDash(revision.VolumeClaimName),
			clioutput.ValueOrDash(revision.Image),
			pinned[revision.Revision],
		})
	}

	return clioutput.Table{
		Columns: []clioutput.Column{
			{Name: "REVISION"},
			{Name: "ENVSPEC"},
			{Name: "VOLUME", MaxWidth: 40, Flexible: true},
			{Name: "IMAGE", MaxWidth: 48, Flexible: true},
			{Name: "WORKSPACES"},
		},
		Rows: rows,
	}
}

// environmentScope returns the scope of environment, which the API server
// defaults to Home.
func environmentScope(environment *workspacesv1alpha1.WorkspaceEnvironment) string {
	if environment.Spec.Scope == "" {
		return string(workspacesv1alpha1.EnvironmentScopeHome)
	}

	return string(environment.Spec.Scope)
}

func revisionOrDash(revision int64) string {
	if revision == 0 {
		return "-"
	}

	return strconv.FormatInt(revision, 10)
}

// readySummary returns the status of the Ready condition of environment,
// with its reason when it is not True, such as AwaitingBuild while the
// current revision is the blank one.
func readySummary(environment *workspacesv1alpha1.WorkspaceEnvironment) string {
	ready := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady)

	switch {
	case ready == nil:
		return "-"
	case ready.Status == metav1.ConditionTrue || ready.Reason == "":
		return string(ready.Status)
	default:
		return string(ready.Status) + " (" + ready.Reason + ")"
	}
}

// isBlankRevision reports whether revision is the blank first revision
// that the controller creates before anything was committed or built, as
// the controller decides it.
func isBlankRevision(revision workspacesv1alpha1.EnvironmentRevision) bool {
	return revision.Revision == 1 && revision.EnvSpecDigest == "" && revision.EnvSpecRef == nil && revision.Image == ""
}

// buildSummary returns the phase of the latest build of environment, with
// the Built condition's reason when the condition is False.
func buildSummary(environment *workspacesv1alpha1.WorkspaceEnvironment) string {
	phase := ""
	if environment.Status.Build != nil {
		phase = string(environment.Status.Build.Phase)
	}

	built := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
	if built == nil || built.Status != metav1.ConditionFalse || built.Reason == "" || lo.Contains(genericBuiltReasons, built.Reason) {
		return clioutput.ValueOrDash(phase)
	}

	if phase == "" {
		return built.Reason
	}

	return phase + " (" + built.Reason + ")"
}

func buildStepsSummary(build *workspacesv1alpha1.EnvironmentBuildStatus) string {
	if build == nil {
		return "-"
	}

	return clioutput.ValueOrDash(strings.Join(lo.Map(build.Steps, func(step workspacesv1alpha1.EnvironmentBuildStep, _ int) string {
		return step.Name + "=" + string(step.Status)
	}), ", "))
}

// activationSummary renders the variables, PATH entries, and hooks of an
// activation on one line.
func activationSummary(activation *workspacesv1alpha1.EnvironmentActivation) string {
	if activation == nil {
		return "-"
	}

	parts := make([]string, 0, 3)
	if len(activation.PathPrepend) > 0 {
		parts = append(parts, "PATH+="+strings.Join(activation.PathPrepend, ":"))
	}

	if len(activation.Env) > 0 {
		parts = append(parts, "env "+strings.Join(lo.Map(activation.Env, func(variable workspacesv1alpha1.EnvironmentVariable, _ int) string {
			return variable.Name + "=" + variable.Value
		}), " "))
	}

	if len(activation.ShellHooks) > 0 {
		parts = append(parts, "hooks "+strings.Join(lo.Map(activation.ShellHooks, func(hook workspacesv1alpha1.EnvironmentActivationShellHook, _ int) string {
			return lo.Ternary(hook.Name != "", hook.Name, hook.Path)
		}), ", "))
	}

	return clioutput.ValueOrDash(strings.Join(parts, "; "))
}

// shortDigest shortens a sha256 EnvSpec digest to its algorithm and first
// shortDigestLength hex digits.
func shortDigest(digest string) string {
	algorithm, hex, found := strings.Cut(digest, ":")
	if !found || len(hex) <= shortDigestLength {
		return digest
	}

	return algorithm + ":" + hex[:shortDigestLength]
}

type showOptions struct {
	revision int64
}

func newShowCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(showOptions)
	cmd := &cobra.Command{
		Use:   "show NAME [--revision N]",
		Short: "Print the EnvSpec of a WorkspaceEnvironment revision",
		Long:  "Print the EnvSpec YAML that a revision of a WorkspaceEnvironment stores, by default its current revision.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if options.revision < 0 {
				return errors.New("--revision must be a positive revision number")
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return writeRevisionEnvSpec(cmd.Context(), cmd.OutOrStdout(), clusterClient.Kube, client.ObjectKey{Name: args[0], Namespace: namespace}, options.revision)
		},
	}
	cmd.Flags().Int64Var(&options.revision, "revision", 0, "Revision to print; defaults to the current revision")

	return cmd
}

// writeRevisionEnvSpec writes the EnvSpec that revision number of the
// environment at key stores, or that its current revision stores when
// number is zero.
func writeRevisionEnvSpec(ctx context.Context, w io.Writer, kube client.Client, key client.ObjectKey, number int64) error {
	environment := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := kube.Get(ctx, key, environment)
	if err != nil {
		return fmt.Errorf("get WorkspaceEnvironment %q: %w", key.Name, err)
	}

	if number == 0 {
		number = environment.Status.CurrentRevision
	}

	revision, found := lo.Find(environment.Status.Revisions, func(revision workspacesv1alpha1.EnvironmentRevision) bool {
		return revision.Revision == number
	})
	if !found {
		numbers := lo.Map(environment.Status.Revisions, func(revision workspacesv1alpha1.EnvironmentRevision, _ int) string {
			return strconv.FormatInt(revision.Revision, 10)
		})

		return fmt.Errorf("WorkspaceEnvironment %s has no revision %d; its revisions are: %s", key.Name, number, clioutput.ValueOrDash(strings.Join(numbers, ", ")))
	}

	if revision.EnvSpecRef == nil {
		return fmt.Errorf("revision %d of WorkspaceEnvironment %s stores no EnvSpec", number, key.Name)
	}

	data, err := readEnvSpec(ctx, kube, key.Namespace, revision)
	if err != nil {
		return err
	}

	_, err = w.Write(data)
	if err != nil {
		return fmt.Errorf("write: %w", err)
	}

	return nil
}

// readEnvSpec returns the EnvSpec that revision, which has an envSpecRef,
// stores in namespace.
func readEnvSpec(ctx context.Context, kube client.Client, namespace string, revision workspacesv1alpha1.EnvironmentRevision) ([]byte, error) {
	configMap := new(corev1.ConfigMap)

	err := kube.Get(ctx, client.ObjectKey{Name: revision.EnvSpecRef.Name, Namespace: namespace}, configMap)
	if err != nil {
		return nil, fmt.Errorf("get EnvSpec of revision %d: %w", revision.Revision, err)
	}

	data, found := configMap.Data[workspacesv1alpha1.EnvironmentEnvSpecKey]
	if !found {
		return nil, fmt.Errorf("ConfigMap %s has no %s", configMap.Name, workspacesv1alpha1.EnvironmentEnvSpecKey)
	}

	return []byte(data), nil
}
