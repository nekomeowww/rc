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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/internal/rcctl/cli"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

// envSpecConfigMapSuffix ends the name of the ConfigMap `env build` creates
// for an environment that names none in spec.envSpec yet.
const envSpecConfigMapSuffix = "-envspec"

type buildOptions struct {
	file   string
	retry  bool
	wait   bool
	output clioutput.Options
}

type logsOptions struct {
	container string
	follow    bool
}

func newBuildCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(buildOptions)
	cmd := &cobra.Command{
		Use:   "build NAME (--file ENVSPEC | --retry)",
		Short: "Define an Environment by an EnvSpec file and build it",
		Long: "Store a local EnvSpec file in the ConfigMap that spec.envSpec names, creating NAME-envspec when it names " +
			"none, and point spec.envSpec at it. The controller replays the EnvSpec into a new revision when its content " +
			"changes; an EnvSpec whose last build failed is built again, and one the current revision has is not. " +
			"--retry builds the EnvSpec of the last failed build again without a file, as after a broken download. " +
			"--wait waits for the build and prints its steps; otherwise follow it with rcctl env logs NAME --follow.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			err := options.output.Validate(false)
			if err != nil {
				return err
			}

			if (options.file == "") == !options.retry {
				return errors.New("pass exactly one of --file and --retry")
			}

			var data []byte

			if options.file != "" {
				var err error

				data, err = os.ReadFile(options.file)
				if err != nil {
					return fmt.Errorf("read EnvSpec: %w", err)
				}

				_, err = envspec.ParseYAML(data)
				if err != nil {
					return fmt.Errorf("EnvSpec %s: %w", options.file, err)
				}
			}

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			key := client.ObjectKey{Name: args[0], Namespace: namespace}

			var digest string

			if data != nil {
				_, err := setEnvSpec(cmd.Context(), clusterClient.Kube, key, data)
				if err != nil {
					return err
				}

				digest = envSpecDigest(data)
			}

			request, retried, err := retryFailedBuild(cmd.Context(), clusterClient.Kube, key, digest)
			if err != nil {
				return err
			}

			switch {
			case retried:
				_, err := fmt.Fprintf(cmd.ErrOrStderr(), "The last build of this EnvSpec failed; building it again (build request %d)\n", request)
				if err != nil {
					return fmt.Errorf("fprintf: %w", err)
				}
			case options.retry:
				return errors.New("the last build of WorkspaceEnvironment " + key.Name + " did not fail, so there is nothing to retry")
			}

			environment := new(workspacesv1alpha1.WorkspaceEnvironment)

			err = clusterClient.Kube.Get(cmd.Context(), key, environment)
			if err != nil {
				return fmt.Errorf("get WorkspaceEnvironment: %w", err)
			}

			if digest == "" && environment.Status.Build != nil {
				digest = environment.Status.Build.EnvSpecDigest
			}

			if !retried {
				request = 0
			}

			err = options.output.PrintDetails(cmd.OutOrStdout(), environment, clusterClient.Kube.Scheme(), envSpecDetailFields(environment, digest, request))
			if err != nil {
				return err
			}

			if !options.wait {
				return nil
			}

			return waitForBuild(cmd.Context(), clusterClient.Kube, key, digest, request, cmd.ErrOrStderr(), time.Second)
		},
	}
	cmd.Flags().StringVarP(&options.file, "file", "f", "", "EnvSpec file as YAML or JSON (required unless --retry)")
	cmd.Flags().BoolVar(&options.retry, "retry", false, "Build the EnvSpec of the last failed build again")
	cmd.Flags().BoolVar(&options.wait, "wait", false, "Wait for the build, printing its steps, and fail when it fails")
	options.output.AddFlags(cmd, false)

	return cmd
}

// retryFailedBuild requests another build of the EnvSpec with digest, or of
// the latest build's EnvSpec when digest is "", when its last build failed,
// by incrementing spec.buildRequest. It returns the build request a retry
// answers, and whether it requested one; the controller never repeats a
// build that succeeded, and builds a changed EnvSpec without a request.
func retryFailedBuild(ctx context.Context, kube client.Client, key client.ObjectKey, digest string) (int64, bool, error) {
	var (
		request int64
		retried bool
	)

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		environment := new(workspacesv1alpha1.WorkspaceEnvironment)

		err := kube.Get(ctx, key, environment)
		if err != nil {
			return fmt.Errorf("get: %w", err)
		}

		request, retried = environment.Spec.BuildRequest, false

		build := environment.Status.Build
		if build == nil || (digest != "" && build.EnvSpecDigest != digest) || buildPhase(environment, build.EnvSpecDigest, 0) != workspacesv1alpha1.EnvironmentBuildPhaseFailed {
			return nil
		}

		environment.Spec.BuildRequest = max(environment.Spec.BuildRequest, build.Request) + 1

		err = kube.Update(ctx, environment)
		if err != nil {
			return fmt.Errorf("update: %w", err)
		}

		request, retried = environment.Spec.BuildRequest, true

		return nil
	})
	if err != nil {
		return 0, false, fmt.Errorf("request a retry of the WorkspaceEnvironment build: %w", err)
	}

	return request, retried, nil
}

// setEnvSpec stores data in the ConfigMap key that spec.envSpec of the
// environment at key selects, or in a new NAME-envspec ConfigMap owned by
// the environment, and points spec.envSpec at it.
func setEnvSpec(ctx context.Context, kube client.Client, key client.ObjectKey, data []byte) (*workspacesv1alpha1.WorkspaceEnvironment, error) {
	environment := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := kube.Get(ctx, key, environment)
	if err != nil {
		return nil, fmt.Errorf("get WorkspaceEnvironment: %w", err)
	}

	selector := corev1.ConfigMapKeySelector{
		Name: key.Name + envSpecConfigMapSuffix,
		Key:  workspacesv1alpha1.EnvironmentEnvSpecKey,
	}
	if environment.Spec.EnvSpec != nil {
		selector = environment.Spec.EnvSpec.ConfigMapRef
	}

	configMap := &corev1.ConfigMap{}
	configMap.Name = selector.Name
	configMap.Namespace = key.Namespace

	_, err = controllerutil.CreateOrUpdate(ctx, kube, configMap, func() error {
		if configMap.Data == nil {
			configMap.Data = make(map[string]string)
		}

		configMap.Data[selector.Key] = string(data)
		// A ConfigMap the user created stays theirs; one created here goes
		// with the environment.
		if configMap.ResourceVersion != "" {
			return nil
		}

		configMap.Labels = map[string]string{
			workspacesv1alpha1.EnvironmentLabel: key.Name,
		}

		return controllerutil.SetOwnerReference(environment, configMap, kube.Scheme())
	})
	if err != nil {
		return nil, fmt.Errorf("write ConfigMap %s: %w", configMap.Name, err)
	}

	if environment.Spec.EnvSpec != nil {
		return environment, nil
	}

	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		err := kube.Get(ctx, key, environment)
		if err != nil {
			return fmt.Errorf("get: %w", err)
		}

		environment.Spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{
			ConfigMapRef: selector,
		}

		return kube.Update(ctx, environment)
	})
	if err != nil {
		return nil, fmt.Errorf("set WorkspaceEnvironment envSpec: %w", err)
	}

	return environment, nil
}

// envSpecDigest is the envSpecDigest the controller records for data.
func envSpecDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// buildPhase returns the phase of the build of the EnvSpec with digest that
// answers build request or a later one: Pending until the controller
// starts it, never the phase of an earlier build, and Succeeded when the
// current revision already has the EnvSpec.
func buildPhase(environment *workspacesv1alpha1.WorkspaceEnvironment, digest string, request int64) workspacesv1alpha1.EnvironmentBuildPhase {
	current, found := lo.Find(environment.Status.Revisions, func(revision workspacesv1alpha1.EnvironmentRevision) bool {
		return revision.Revision == environment.Status.CurrentRevision
	})
	switch {
	case found && current.EnvSpecDigest == digest:
		return workspacesv1alpha1.EnvironmentBuildPhaseSucceeded
	case environment.Status.Build != nil && environment.Status.Build.EnvSpecDigest == digest && environment.Status.Build.Request >= request &&
		environment.Status.Build.Phase != "":
		return environment.Status.Build.Phase
	default:
		return workspacesv1alpha1.EnvironmentBuildPhasePending
	}
}

// waitForBuild waits until the build of the EnvSpec with digest finishes,
// writing each step as it completes and any actionable build Pod waiting
// updates to w. It fails with the Built condition's message when the build
// fails.
func waitForBuild(ctx context.Context, kube client.Client, key client.ObjectKey, digest string, request int64, w io.Writer, interval time.Duration) error {
	printed := make(set.Set[string])
	lastWaiting := ""
	marks := map[workspacesv1alpha1.EnvironmentBuildStepStatus]string{
		workspacesv1alpha1.EnvironmentBuildStepStatusCompleted: "✓",
		workspacesv1alpha1.EnvironmentBuildStepStatusCached:    "✓",
		workspacesv1alpha1.EnvironmentBuildStepStatusFailed:    "✗",
	}

	err := cli.WaitUntil(ctx, interval, func(ctx context.Context) (bool, error) {
		environment := new(workspacesv1alpha1.WorkspaceEnvironment)

		err := kube.Get(ctx, key, environment)
		if err != nil {
			return false, fmt.Errorf("get: %w", err)
		}

		currentBuild := environment.Status.Build != nil &&
			environment.Status.Build.EnvSpecDigest == digest &&
			environment.Status.Build.Request >= request

		if currentBuild {
			for _, step := range environment.Status.Build.Steps {
				mark, finished := marks[step.Status]
				if !finished || printed.Contains(step.Name) {
					continue
				}

				printed.Insert(step.Name)

				_, err := fmt.Fprintf(w, "  %s %s\n", mark, step.Name)
				if err != nil {
					return false, fmt.Errorf("fprintf: %w", err)
				}
			}
		}

		built := meta.FindStatusCondition(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionBuilt)
		switch buildPhase(environment, digest, request) {
		case workspacesv1alpha1.EnvironmentBuildPhaseSucceeded:
			_, err := fmt.Fprintf(w, "Built revision %d of %s\n", environment.Status.CurrentRevision, key.Name)
			if err != nil {
				return true, fmt.Errorf("fprintf: %w", err)
			}

			return true, nil
		case workspacesv1alpha1.EnvironmentBuildPhaseFailed:
			message := "the build failed"
			if built != nil {
				message = built.Message
			}

			return false, fmt.Errorf("build of WorkspaceEnvironment %s failed: %s", key.Name, message)
		default:
			waiting := ""
			if currentBuild && built != nil &&
				built.Status == metav1.ConditionFalse &&
				built.Reason == workspacesv1alpha1.EnvironmentReasonBuildPodWaiting {
				waiting = built.Message
			}

			if waiting != "" && waiting != lastWaiting {
				_, err := fmt.Fprintf(w, "  ! %s\n", waiting)
				if err != nil {
					return false, fmt.Errorf("fprintf: %w", err)
				}
			}

			lastWaiting = waiting

			return false, nil
		}
	})
	if err != nil && lastWaiting != "" && ctx.Err() != nil {
		return fmt.Errorf("build of WorkspaceEnvironment %s stayed waiting (%s): %w", key.Name, lastWaiting, err)
	}

	return err
}

func envSpecDetailFields(environment *workspacesv1alpha1.WorkspaceEnvironment, digest string, request int64) []clioutput.Field {
	configMap := ""
	if environment.Spec.EnvSpec != nil {
		configMap = environment.Spec.EnvSpec.ConfigMapRef.Name + "/" + environment.Spec.EnvSpec.ConfigMapRef.Key
	}

	phase := string(buildPhase(environment, digest, request))

	return []clioutput.Field{
		{
			Name:  "Name",
			Value: environment.Name,
		},
		{
			Name:  "EnvSpec",
			Value: clioutput.ValueOrDash(configMap),
		},
		{
			Name:  "Current revision",
			Value: environment.Status.CurrentRevision,
		},
		{
			Name:  "Build phase",
			Value: clioutput.ValueOrDash(phase),
		},
	}
}

func newLogsCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	options := new(logsOptions)
	cmd := &cobra.Command{
		Use:   "logs NAME",
		Short: "Print the logs of the latest Environment build",
		Long: "Print the logs of the Pod in status.build.podName, the latest replay or capture of spec.envSpec, which " +
			"stays until the next build. Without --container it prints every container of the Pod in the order they run. " +
			"--follow waits for a build that has not started.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return err
			}

			return writeBuildLogs(cmd.Context(), clusterClient.Kube, clusterClient.Kubernetes, client.ObjectKey{Name: args[0], Namespace: namespace}, *options, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVarP(&options.container, "container", "c", "", "Print only this container")
	cmd.Flags().BoolVarP(&options.follow, "follow", "f", false, "Follow the logs while the build runs")

	return cmd
}

// waitForContainer waits until container of the Pod at key has started, as
// a log stream of a waiting container fails, such as in a Pending build Pod.
func waitForContainer(ctx context.Context, kube client.Client, key client.ObjectKey, container string) error {
	return cli.WaitUntil(ctx, 200*time.Millisecond, func(ctx context.Context) (bool, error) {
		pod := new(corev1.Pod)

		err := kube.Get(ctx, key, pod)
		if err != nil {
			return false, fmt.Errorf("get build Pod: %w", err)
		}

		status, found := lo.Find(slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses), func(status corev1.ContainerStatus) bool {
			return status.Name == container
		})

		return found && status.State.Waiting == nil, nil
	})
}

// writeBuildLogs writes the logs of the build Pod of the environment at key
// to w: of options.container, or of its init containers and containers in
// order, each after a header.
func writeBuildLogs(ctx context.Context, kube client.Client, clientset kubernetes.Interface, key client.ObjectKey, options logsOptions, w io.Writer) error {
	environment := new(workspacesv1alpha1.WorkspaceEnvironment)
	pod := new(corev1.Pod)
	// fetch reports whether the build Pod exists. With --follow, a build that
	// the controller has not started yet is waited for.
	fetch := func(ctx context.Context) (bool, error) {
		err := kube.Get(ctx, key, environment)
		if err != nil {
			return false, fmt.Errorf("get WorkspaceEnvironment: %w", err)
		}

		if environment.Status.Build == nil || environment.Status.Build.PodName == "" {
			if options.follow {
				return false, nil
			}

			return false, fmt.Errorf("WorkspaceEnvironment %q has no build Pod", key.Name)
		}

		err = kube.Get(ctx, client.ObjectKey{Name: environment.Status.Build.PodName, Namespace: key.Namespace}, pod)
		if apierrors.IsNotFound(err) && options.follow {
			return false, nil
		}

		if err != nil {
			return false, fmt.Errorf("get build Pod: %w", err)
		}

		return true, nil
	}

	err := cli.WaitUntil(ctx, time.Second, fetch)
	if err != nil {
		return err
	}

	containers := []string{
		options.container,
	}
	if options.container == "" {
		containers = lo.Map(slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers), func(container corev1.Container, _ int) string {
			return container.Name
		})
	}

	for _, container := range containers {
		if options.follow {
			err := waitForContainer(ctx, kube, client.ObjectKeyFromObject(pod), container)
			if err != nil {
				return err
			}
		}

		if len(containers) > 1 {
			_, err := fmt.Fprintf(w, "==> %s <==\n", container)
			if err != nil {
				return fmt.Errorf("fprintf: %w", err)
			}
		}

		stream, err := clientset.CoreV1().Pods(key.Namespace).GetLogs(pod.Name, &corev1.PodLogOptions{
			Container: container,
			Follow:    options.follow,
		}).Stream(ctx)
		if err != nil {
			return fmt.Errorf("get logs of container %s: %w", container, err)
		}

		_, err = io.Copy(w, stream)
		_ = stream.Close()

		if err != nil {
			return fmt.Errorf("read logs of container %s: %w", container, err)
		}
	}

	return nil
}
