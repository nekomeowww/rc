package repositories

import (
	"context"
	"io"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
)

func TestWorktreeClientWaitWritesBootstrapLogsBeforeReturningFailure(t *testing.T) {
	t.Parallel()

	worktree := &repositoriesv1alpha1.Worktree{
		Name: execTestWorktree, Namespace: execTestNamespace,
		Status: repositoriesv1alpha1.WorktreeStatus{
			JobName: "feature-bootstrap",
			Conditions: []metav1.Condition{{
				Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionFalse,
				Reason: string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed), Message: "Job reached its backoff limit",
			}},
		},
	}
	scheme := runtime.NewScheme()
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree).Build()
	logsWritten := false
	client := &WorktreeClient{
		Client: kubeClient,
		writeLogs: func(_ context.Context, namespace, jobName string, _ io.Writer) ([]string, error) {
			logsWritten = true

			assert.Equal(t, worktree.Namespace, namespace)
			assert.Equal(t, worktree.Status.JobName, jobName)

			return []string{"feature-bootstrap-pod"}, nil
		},
	}

	err := client.Wait(context.Background(), worktree, io.Discard)

	require.Error(t, err)
	assert.True(t, logsWritten, "write Bootstrap Pod logs")
	require.ErrorContains(t, err, `Worktree "`+execTestWorktree+`", Job "feature-bootstrap", Pod "feature-bootstrap-pod"`)
	assert.ErrorContains(t, err, "Job reached its backoff limit")
}

func TestWorktreeExecClientStartPreservesArgv(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	worktree := &repositoriesv1alpha1.Worktree{
		Name:      execTestWorktree,
		Namespace: execTestNamespace,
		UID:       execTestWorktreeUID,
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree).Build()
	execClient := &WorktreeExecClient{Client: kubeClient}

	exec, err := execClient.Start(context.Background(), WorktreeExecRequest{
		Namespace: execTestNamespace,
		Worktree:  execTestWorktree,
		Command:   []string{execTestGit, execTestStatus, execTestShort},
	})

	require.NoError(t, err)
	assert.NotEmpty(t, exec.Name)
	assert.Equal(t, execTestWorktree, exec.Spec.WorktreeRef.Name)
	assert.Equal(t, []string{execTestGit, execTestStatus, execTestShort}, exec.Spec.Command)
}

// ROOT CAUSE:
//
// WorktreeExecClient.Start created WorktreeExec objects without an
// OwnerReference to the parent Worktree. Deleting the Worktree left
// WorktreeExec objects and their Jobs/Pods behind, which could strand the
// child PVC in Terminating under kubernetes.io/pvc-protection.
//
// WorktreeExecClient.Start now fetches the parent Worktree and attaches a
// non-controller OwnerReference before creating the WorktreeExec, failing fast
// when the parent Worktree does not exist.
func TestWorktreeExecClientStart(t *testing.T) {
	t.Parallel()

	t.Run("attaches non-controller OwnerReference to parent Worktree", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

		worktree := &repositoriesv1alpha1.Worktree{
			Name:      execTestWorktree,
			Namespace: execTestNamespace,
			UID:       execTestWorktreeUID,
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree).Build()
		execClient := &WorktreeExecClient{Client: kubeClient}

		exec, err := execClient.Start(t.Context(), WorktreeExecRequest{
			Namespace: execTestNamespace,
			Worktree:  worktree.Name,
			Command:   []string{execTestGit, execTestStatus},
		})
		require.NoError(t, err)

		persisted := new(repositoriesv1alpha1.WorktreeExec)
		require.NoError(t, kubeClient.Get(t.Context(), types.NamespacedName{
			Name:      exec.Name,
			Namespace: exec.Namespace,
		}, persisted))
		require.Len(t, persisted.OwnerReferences, 1, "deleting the Worktree must garbage-collect its exec requests")

		owner := persisted.OwnerReferences[0]
		assert.Equal(t, repositoriesv1alpha1.GroupVersion.String(), owner.APIVersion)
		assert.Equal(t, "Worktree", owner.Kind)
		assert.Equal(t, worktree.Name, owner.Name)
		assert.Equal(t, worktree.UID, owner.UID)
		assert.Nil(t, owner.Controller)
		assert.Nil(t, owner.BlockOwnerDeletion)
	})

	t.Run("fails fast without creating WorktreeExec when parent Worktree is missing", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

		kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
		execClient := &WorktreeExecClient{Client: kubeClient}

		_, err := execClient.Start(t.Context(), WorktreeExecRequest{
			Namespace: execTestNamespace,
			Worktree:  execTestWorktree,
			Command:   []string{execTestGit, execTestStatus},
		})
		require.ErrorContains(t, err, `get Worktree "feature"`)

		execs := new(repositoriesv1alpha1.WorktreeExecList)
		require.NoError(t, kubeClient.List(t.Context(), execs))
		assert.Empty(t, execs.Items, "an exec request for a missing Worktree must not be left behind")
	})
}

func TestWorktreeExecClientWaitPreservesJobLostConditionWhenLogsAreGone(t *testing.T) {
	t.Parallel()

	exec := &repositoriesv1alpha1.WorktreeExec{
		Name: "feature-exec", Namespace: execTestNamespace,
		Status: repositoriesv1alpha1.WorktreeExecStatus{
			JobName: "feature-exec",
			Conditions: []metav1.Condition{{
				Type: repositoriesv1alpha1.WorktreeExecConditionSucceeded, Status: metav1.ConditionFalse,
				Reason: "JobLost", Message: "Command Job disappeared before its terminal result was recorded",
			}},
		},
	}
	scheme := runtime.NewScheme()
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(exec).Build()
	execClient := &WorktreeExecClient{Client: kubeClient, Kubernetes: kubernetesfake.NewSimpleClientset()}

	err := execClient.Wait(context.Background(), exec, io.Discard)

	require.Error(t, err)
	require.ErrorContains(t, err, "Command Job disappeared before its terminal result was recorded")
	assert.ErrorContains(t, err, "has no Pods")
}

func TestWorktreeClientWaitReturnsStorageFailure(t *testing.T) {
	t.Parallel()

	for _, reason := range []string{
		string(repositoriesv1alpha1.WorktreeReasonCloneSizeTooSmall),
		string(repositoriesv1alpha1.WorktreeReasonCloneStorageInvalid),
		string(repositoriesv1alpha1.WorktreeReasonVolumeClaimLost),
	} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()

			scheme := runtime.NewScheme()
			require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

			worktree := &repositoriesv1alpha1.Worktree{
				Name: "rejected-clone", Namespace: execTestNamespace,
				Status: repositoriesv1alpha1.WorktreeStatus{Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionFalse, Reason: reason, Message: "invalid clone storage"}}},
			}
			c := &WorktreeClient{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree).Build()}

			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()

			err := c.Wait(ctx, worktree, io.Discard)
			require.ErrorContains(t, err, "invalid clone storage")
			assert.NotErrorIs(t, err, context.DeadlineExceeded, "CLI must fail promptly rather than wait for a PVC that cannot be created")
		})
	}
}

func TestWorktreeClientStartSetsLabels(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	repository := &repositoriesv1alpha1.Repository{Name: repositoryTestName, Namespace: repositoryTestNamespace}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(repository).Build()
	labels := map[string]string{
		"example.com/team": "platform",
	}

	worktree, err := (&WorktreeClient{Client: kubeClient}).Start(context.Background(), WorktreeAddRequest{
		Namespace:  repositoryTestNamespace,
		Repository: repository.Name,
		Name:       "feature",
		Detach:     true,
		Labels:     labels,
	})

	require.NoError(t, err)

	persisted := new(repositoriesv1alpha1.Worktree)
	require.NoError(t, kubeClient.Get(context.Background(), types.NamespacedName{Namespace: worktree.Namespace, Name: worktree.Name}, persisted))
	assert.Equal(t, labels, persisted.Labels, "copy --label values into metadata.labels")
}

func TestWorktreeClientRetryAndWait(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		scheme := runtime.NewScheme()
		require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

		failed := &repositoriesv1alpha1.Worktree{
			Name:      "wt-failed",
			Namespace: execTestNamespace,
			Status: repositoriesv1alpha1.WorktreeStatus{
				Conditions: []metav1.Condition{
					{
						Type:    repositoriesv1alpha1.WorktreeConditionCheckoutReady,
						Status:  metav1.ConditionFalse,
						Reason:  string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed),
						Message: "old failure",
					},
					{
						Type:    repositoriesv1alpha1.WorktreeConditionReady,
						Status:  metav1.ConditionFalse,
						Reason:  string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed),
						Message: "old failure",
					},
				},
			},
		}

		var polls atomic.Int32

		kube := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(failed).
			WithObjects(failed).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, c ctrlclient.WithWatch, key ctrlclient.ObjectKey, obj ctrlclient.Object, opts ...ctrlclient.GetOption) error {
					err := c.Get(ctx, key, obj, opts...)
					if err != nil {
						return err
					}

					wt, ok := obj.(*repositoriesv1alpha1.Worktree)
					if !ok || worktreeobj.BootstrapRetryToken(wt) == "" {
						return nil
					}

					// First poll still shows the stale BootstrapFailed status;
					// second poll reflects controller convergence.
					if polls.Add(1) >= 2 {
						wt.Status.ObservedBootstrapRetry = worktreeobj.BootstrapRetryToken(wt)
						wt.Status.Conditions = []metav1.Condition{
							{
								Type:   repositoriesv1alpha1.WorktreeConditionCheckoutReady,
								Status: metav1.ConditionTrue,
							},
							{
								Type:   repositoriesv1alpha1.WorktreeConditionReady,
								Status: metav1.ConditionTrue,
							},
						}
					}

					return nil
				},
			}).
			Build()

		c := &WorktreeClient{Client: kube}

		updated, err := c.Retry(t.Context(), execTestNamespace, failed.Name)
		require.NoError(t, err)
		assert.NotEmpty(t, worktreeobj.BootstrapRetryToken(updated))

		require.NoError(t, c.Wait(t.Context(), updated, io.Discard))
		assert.GreaterOrEqual(t, polls.Load(), int32(2), "Wait must keep polling past stale BootstrapFailed until ObservedBootstrapRetry matches")
	})
}

// ROOT CAUSE:
//
// Wait ignored every Ready condition until the controller acknowledged the
// retry. A lost PVC or a foreign Job prevents that acknowledgement, so the
// CLI waited forever. Only the previous BootstrapFailed result is stale.
func TestWorktreeClientWaitPendingRetry(t *testing.T) {
	t.Parallel()

	for _, reason := range []repositoriesv1alpha1.WorktreeReason{
		repositoriesv1alpha1.WorktreeReasonVolumeClaimLost,
		repositoriesv1alpha1.WorktreeReasonBootstrapJobConflict,
	} {
		t.Run(string(reason), func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				scheme := runtime.NewScheme()
				require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

				worktree := &repositoriesv1alpha1.Worktree{
					Name:      execTestWorktree,
					Namespace: execTestNamespace,
					Annotations: map[string]string{
						worktreeobj.BootstrapRetryAnnotation: "retry-1",
					},
					Status: repositoriesv1alpha1.WorktreeStatus{
						Conditions: []metav1.Condition{{
							Type:    repositoriesv1alpha1.WorktreeConditionReady,
							Status:  metav1.ConditionFalse,
							Reason:  string(reason),
							Message: "cannot start checkout",
						}},
					},
				}
				c := &WorktreeClient{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(worktree).Build()}

				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()

				err := c.Wait(ctx, worktree, io.Discard)
				require.Error(t, err)
				assert.EqualError(t, err, "worktree \""+worktree.Name+"\" failed: cannot start checkout")
			})
		})
	}
}
