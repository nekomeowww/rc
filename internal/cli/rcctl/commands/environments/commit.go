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
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"
	"golang.org/x/term"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/internal/cli/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/cli/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/internal/cli/rcctl/progress"
	workspaceservice "github.com/nekomeowww/rc/internal/cli/rcctl/workspaces"
	"github.com/nekomeowww/rc/internal/execution"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

type commitOptions struct {
	edit   bool
	yes    bool
	dryRun bool
	output clioutput.Options
}

// draftProposer proposes an EnvSpec from the files an edit session changed
// inside the draft of environment.
type draftProposer interface {
	Propose(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, current []byte) (*execution.EnvironmentProposal, error)
}

// commitTerminal is the interactive TTY and external editor boundary of `env
// commit`.
type commitTerminal interface {
	IsInteractive() bool
	Edit(path string) error
}

type osTerminal struct {
	input io.Reader
}

func (t osTerminal) IsInteractive() bool {
	file, ok := t.input.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

func (osTerminal) Edit(path string) error {
	return runEditor(path)
}

func newCommitCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(commitOptions)
	cmd := &cobra.Command{
		Use:   "commit NAME",
		Short: "Review the files an edit session changed and promote Environment draft to current",
		Long: "Review the files the edit session changed in Environment draft and the EnvSpec they propose, then promote " +
			"draft to current with that EnvSpec. Changed manifests, such as pixi.toml or mise.toml, become declarations; " +
			"other small text files are kept as files, and what cannot be replayed lives only in the snapshot or image. " +
			"--edit opens the proposed EnvSpec in $EDITOR before the commit; --yes commits without asking; " +
			"--dry-run only prints the review.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			err := options.output.Validate(false)
			if err != nil {
				return err
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			proposer := podDraftProposer{
				clusterClient: clusterClient,
				status:        cmd.ErrOrStderr(),
			}
			terminal := osTerminal{input: cmd.InOrStdin()}

			return commitEnvironment(cmd, clusterClient.Kube, proposer, terminal, client.ObjectKey{Name: args[0], Namespace: namespace}, *options)
		},
	}
	cmd.Flags().BoolVar(&options.edit, "edit", false, "Edit the proposed EnvSpec in $EDITOR before committing")
	cmd.Flags().BoolVarP(&options.yes, "yes", "y", false, "Commit the proposed EnvSpec without asking")
	cmd.Flags().BoolVar(&options.dryRun, "dry-run", false, "Print the review and the proposed EnvSpec without committing")
	options.output.AddFlags(cmd, false)

	return cmd
}

// commitEnvironment proposes an EnvSpec from the files the edit session of
// the environment at key, shows the review, and, once accepted, writes the
// pending commit ConfigMap and requests the commit.
//
//nolint:gocyclo // linear interactive commit workflow with review/edit/confirm stages
func commitEnvironment(
	cmd *cobra.Command,
	kube client.Client,
	proposer draftProposer,
	terminal commitTerminal,
	key client.ObjectKey,
	options commitOptions,
) error {
	ctx := cmd.Context()

	environment := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := kube.Get(ctx, key, environment)
	if err != nil {
		return fmt.Errorf("get WorkspaceEnvironment: %w", err)
	}

	current, err := readCurrentEnvSpec(ctx, kube, environment)
	if err != nil {
		return err
	}

	proposal, err := proposer.Propose(ctx, environment, current)
	if err != nil {
		return err
	}

	structured := options.output.Format == clioutput.FormatJSON || options.output.Format == clioutput.FormatYAML
	if structured {
		err := options.output.PrintValueDetails(cmd.OutOrStdout(), proposal, nil)
		if err != nil {
			return err
		}
	} else {
		err := writeReview(cmd.OutOrStdout(), proposal, environment.Spec.Scope)
		if err != nil {
			return err
		}
	}

	spec := proposal.Spec
	if !structured {
		err := writeCommitWarnings(cmd.OutOrStdout(), environment, spec)
		if err != nil {
			return err
		}
	}

	if environment.Spec.Scope != workspacesv1alpha1.EnvironmentScopePrefix && spec != nil && len(spec.Overlays) > 0 {
		names := lo.Map(spec.Overlays, func(overlay envspec.OverlayRef, _ int) string { return overlay.Name })

		return fmt.Errorf("WorkspaceEnvironment %s is a Home environment, and overlays %s install under %s, outside its home volume, so the revision would lose them; "+
			"put them in a Prefix environment (a WorkspaceEnvironment with scope: Prefix), or drop them with --edit",
			environment.Name, strings.Join(names, ", "), envspec.DefaultOverlayMountRoot)
	}

	if proposal.EmptyPrefix != "" && !options.dryRun {
		return fmt.Errorf("the directory %s of Prefix environment %s is empty, so the commit would give Workspaces nothing; install into $%s and commit again",
			proposal.EmptyPrefix, environment.Name, execution.PrefixVariable)
	}

	if options.dryRun {
		if structured {
			return nil
		}

		data, err := yaml.Marshal(spec)
		if err != nil {
			return fmt.Errorf("encode proposed EnvSpec: %w", err)
		}

		_, err = fmt.Fprintf(cmd.OutOrStdout(), "\n%s", data)
		if err != nil {
			return fmt.Errorf("fprintf: %w", err)
		}

		return nil
	}

	prompts := bufio.NewReader(cmd.InOrStdin())

	if options.edit {
		if !terminal.IsInteractive() {
			return errors.New("--edit needs a terminal: standard input is not a terminal")
		}

		spec, err = editEnvSpec(cmd.ErrOrStderr(), prompts, terminal.Edit, spec)
		if err != nil {
			return err
		}
	}

	if !options.yes {
		if !terminal.IsInteractive() {
			return fmt.Errorf("refusing to commit WorkspaceEnvironment %q without confirmation: standard input is not a terminal; "+
				"review with --dry-run, then pass --yes", key.Name)
		}

		accepted, err := confirm(cmd.ErrOrStderr(), prompts, fmt.Sprintf("Commit this EnvSpec to %s? [y/N] ", key.Name))
		if err != nil {
			return err
		}

		if !accepted {
			_, err := fmt.Fprintln(cmd.ErrOrStderr(), "Commit cancelled")
			if err != nil {
				return fmt.Errorf("fprintln: %w", err)
			}

			return nil
		}
	}

	err = writePendingCommit(ctx, kube, environment, spec, proposal.Activation)
	if err != nil {
		return err
	}

	requested, err := requestCommit(ctx, kube, key)
	if err != nil {
		return err
	}

	indicator := progress.Start(cmd.ErrOrStderr(), "committing Environment...")
	revision, err := waitCommitted(ctx, kube, key, requested)

	indicator.Stop()

	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Committed revision %d of %s\n", revision, key.Name)
	if err != nil {
		return fmt.Errorf("fprintf: %w", err)
	}

	return nil
}

// writeCommitWarnings warns about a system part that Workspaces cannot use:
// one in a Home environment that captures no image, and one in a Prefix
// environment, which never applies it.
func writeCommitWarnings(w io.Writer, environment *workspacesv1alpha1.WorkspaceEnvironment, spec *envspec.EnvSpec) error {
	if spec == nil || spec.System == nil || (len(spec.System.Packages) == 0 && len(spec.System.Layers) == 0) {
		return nil
	}

	var warning string

	switch {
	case environment.Spec.Scope == workspacesv1alpha1.EnvironmentScopePrefix:
		warning = fmt.Sprintf("The EnvSpec changes the system, but Prefix environment %s never applies the system part; move it to the Home environment", environment.Name)
	case environment.Spec.Distribution == nil || environment.Spec.Distribution.Image == nil:
		warning = fmt.Sprintf("The EnvSpec changes the system, but WorkspaceEnvironment %s has no spec.distribution.image, so no image captures the system part "+
			"and Workspaces refuse the revision; set spec.distribution.image, or drop the system part with --edit", environment.Name)
	default:
		return nil
	}

	_, err := fmt.Fprintf(w, "  ! %s\n", warning)
	if err != nil {
		return fmt.Errorf("fprintf: %w", err)
	}

	return nil
}

// readCurrentEnvSpec returns the EnvSpec of the current revision of
// environment as stored, or nil when the revision has none.
func readCurrentEnvSpec(ctx context.Context, kube client.Client, environment *workspacesv1alpha1.WorkspaceEnvironment) ([]byte, error) {
	revision, found := lo.Find(environment.Status.Revisions, func(revision workspacesv1alpha1.EnvironmentRevision) bool {
		return revision.Revision == environment.Status.CurrentRevision
	})
	if !found || revision.EnvSpecRef == nil {
		return nil, nil
	}

	return readEnvSpec(ctx, kube, environment.Namespace, revision)
}

// podDraftProposer runs `rc-kube env propose` against the draft through a
// WorkspaceExec, passing the current EnvSpec on standard input. Progress goes
// to status.
type podDraftProposer struct {
	clusterClient *cluster.Client
	status        io.Writer
}

func (p podDraftProposer) Propose(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	current []byte,
) (*execution.EnvironmentProposal, error) {
	platform, err := rcplatform.Resolve(rcplatform.Target{
		OS: environment.Spec.OS,
	})
	if err != nil {
		return nil, err
	}
	// The draft runs in an editor Pod the controller creates, which
	// injects rc-kube, so the platform's executable is the one it runs.
	executable := platform.ProcessTarget(environment.Namespace, "", "").Executable

	processCommand := []string{
		executable,
		"env",
		"propose",
		"--output",
		"json",
	}
	if len(current) > 0 {
		processCommand = append(processCommand, "--current", "-")
	} else {
		processCommand = append(processCommand, "--base-image", environment.EditorImage())
	}

	processClient := &workspaceservice.ProcessClient{
		Kube:    p.clusterClient.Kube,
		Runtime: p.clusterClient.Processes,
		Config:  p.clusterClient.Config,
	}
	request := workspaceservice.ProcessStartRequest{
		Namespace: environment.Namespace,
		Target: workspacesv1alpha1.WorkspaceExecTargetReference{
			Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment,
			Name: environment.Name,
		},
		Command:    processCommand,
		Stdin:      true,
		NamePrefix: "env-propose",
	}
	output := new(bytes.Buffer)

	streams := workspaceservice.AttachStreams{
		Input:           bytes.NewReader(current),
		Output:          output,
		ErrorOutput:     p.status,
		Lossless:        true,
		CloseInputOnEOF: true,
	}

	err = runDraftProcess(ctx, processClient, request, streams)
	if err != nil {
		return nil, fmt.Errorf("propose EnvSpec in Environment draft: %w: %s", err, strings.TrimSpace(output.String()))
	}

	proposal := new(execution.EnvironmentProposal)

	err = json.Unmarshal(output.Bytes(), proposal)
	if err != nil {
		return nil, fmt.Errorf("decode proposed EnvSpec: %w", err)
	}

	return proposal, nil
}

// editEnvSpec opens spec as YAML in an editor until it parses as a valid
// EnvSpec or the user gives up.
func editEnvSpec(status io.Writer, prompts *bufio.Reader, edit func(string) error, spec *envspec.EnvSpec) (*envspec.EnvSpec, error) {
	data, err := yaml.Marshal(spec)
	if err != nil {
		return nil, fmt.Errorf("encode proposed EnvSpec: %w", err)
	}

	file, err := os.CreateTemp("", "rcctl-envspec-*.yaml")
	if err != nil {
		return nil, fmt.Errorf("create EnvSpec file to edit: %w", err)
	}

	defer func() {
		_ = os.Remove(file.Name())
	}()

	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		return nil, fmt.Errorf("write EnvSpec file to edit: %w", err)
	}

	for {
		err := edit(file.Name())
		if err != nil {
			return nil, fmt.Errorf("edit EnvSpec: %w", err)
		}

		data, err := os.ReadFile(file.Name())
		if err != nil {
			return nil, fmt.Errorf("read edited EnvSpec: %w", err)
		}

		edited, parseErr := envspec.ParseYAML(data)
		if parseErr == nil {
			return edited, nil
		}

		_, err = fmt.Fprintf(status, "The edited EnvSpec is invalid:\n%v\n", parseErr)
		if err != nil {
			return nil, fmt.Errorf("fprintf: %w", err)
		}

		again, err := confirm(status, prompts, "Edit it again? [y/N] ")
		if err != nil {
			return nil, err
		}

		if !again {
			return nil, fmt.Errorf("edited EnvSpec is invalid: %w", parseErr)
		}
	}
}

// runEditor opens path in $VISUAL or $EDITOR, else in the platform's
// default editor, connected to the terminal of rcctl.
func runEditor(path string) error {
	editor := strings.Fields(lo.CoalesceOrEmpty(os.Getenv("VISUAL"), os.Getenv("EDITOR")))
	if len(editor) == 0 {
		editor = []string{lo.Ternary(goruntime.GOOS == "windows", "notepad", "vi")}
	}

	process := exec.CommandContext(context.Background(), editor[0], append(editor[1:], path)...)
	process.Stdin = os.Stdin
	process.Stdout = os.Stdout
	process.Stderr = os.Stderr

	wrapErr := process.Run()
	if wrapErr != nil {
		return fmt.Errorf("run: %w", wrapErr)
	}

	return nil
}

// confirm asks question on status and reports whether the answer read from
// prompts is yes.
func confirm(status io.Writer, prompts *bufio.Reader, question string) (bool, error) {
	_, err := fmt.Fprint(status, question)
	if err != nil {
		return false, fmt.Errorf("fprint: %w", err)
	}

	answer, err := prompts.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read answer: %w", err)
	}

	return lo.Contains([]string{"y", "yes"}, strings.ToLower(strings.TrimSpace(answer))), nil
}

// writePendingCommit creates or replaces the pending commit ConfigMap of
// environment with spec and activation, owned by environment so it does
// not outlive it.
func writePendingCommit(
	ctx context.Context,
	kube client.Client,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	spec *envspec.EnvSpec,
	activation workspacesv1alpha1.EnvironmentActivation,
) error {
	specData, err := yaml.Marshal(spec)
	if err != nil {
		return fmt.Errorf("encode EnvSpec: %w", err)
	}

	activationData, err := json.Marshal(activation)
	if err != nil {
		return fmt.Errorf("encode activation: %w", err)
	}

	configMap := &corev1.ConfigMap{}
	configMap.Name = workspacesv1alpha1.EnvironmentPendingCommitName(environment.Name)
	configMap.Namespace = environment.Namespace

	_, err = controllerutil.CreateOrUpdate(ctx, kube, configMap, func() error {
		configMap.Labels = lo.Assign(configMap.Labels, map[string]string{
			workspacesv1alpha1.EnvironmentLabel: environment.Name,
		})
		configMap.Data = map[string]string{
			workspacesv1alpha1.EnvironmentEnvSpecKey:    string(specData),
			workspacesv1alpha1.EnvironmentActivationKey: string(activationData),
		}

		return controllerutil.SetOwnerReference(environment, configMap, kube.Scheme())
	})
	if err != nil {
		return fmt.Errorf("write ConfigMap %s: %w", configMap.Name, err)
	}

	return nil
}

// requestCommit increments spec.commit of the environment at key and
// returns the requested value.
func requestCommit(ctx context.Context, kube client.Client, key client.ObjectKey) (int64, error) {
	var requested int64

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		environment := new(workspacesv1alpha1.WorkspaceEnvironment)

		err := kube.Get(ctx, key, environment)
		if err != nil {
			return fmt.Errorf("get: %w", err)
		}

		environment.Spec.Commit++
		requested = environment.Spec.Commit

		return kube.Update(ctx, environment)
	})
	if err != nil {
		return 0, fmt.Errorf("request Environment commit: %w", err)
	}

	return requested, nil
}

// waitCommitted waits until the controller promoted the commit requested,
// and returns the revision it became, or until it rejected it.
func waitCommitted(ctx context.Context, kube client.Client, key client.ObjectKey, requested int64) (int64, error) {
	var revision int64

	err := wait.PollUntilContextCancel(ctx, 300*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		current := new(workspacesv1alpha1.WorkspaceEnvironment)

		err := kube.Get(ctx, key, current)
		if err != nil {
			return false, fmt.Errorf("get: %w", err)
		}

		if current.Status.CommittedRequest >= requested {
			revision = current.Status.CurrentRevision
			return true, nil
		}

		condition := meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionDraftReady)
		if condition != nil && condition.ObservedGeneration == current.Generation {
			switch condition.Reason {
			case "NoDraft", "ActiveProcesses", "DraftMissing", "InvalidPendingCommit", "UnsupportedRuntime", "UnsupportedEnvSpecFields", "OverlaysNeedPrefix", "CaptureFailed":
				return false, fmt.Errorf("environment commit rejected: %s", condition.Message)
			}
		}

		return false, nil
	})

	return revision, err
}
