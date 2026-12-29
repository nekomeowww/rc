package repositories

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// WorktreeAddRequest describes one independent child volume and Git checkout
// request.
type WorktreeAddRequest struct {
	Namespace    string
	Repository   string
	Name         string
	Branch       string
	ResetBranch  string
	Ref          string
	Detach       bool
	Orphan       bool
	NoCheckout   bool
	Lock         bool
	LockReason   string
	StorageClass string
	Size         *resource.Quantity
	AccessModes  []corev1.PersistentVolumeAccessMode
	// Labels become the Worktree's metadata.labels.
	Labels map[string]string
}

// WorktreeClient creates Worktree resources and observes their bootstrap Jobs.
type WorktreeClient struct {
	client.Client

	Kubernetes kubernetes.Interface
	writeLogs  func(context.Context, string, string, io.Writer) ([]string, error)
}

// Start resolves the Repository selector and creates a Worktree resource.
func (c *WorktreeClient) Start(ctx context.Context, request WorktreeAddRequest) (*repositoriesv1alpha1.Worktree, error) {
	repository, err := ResolveRepository(ctx, c.Client, request.Namespace, request.Repository)
	if err != nil {
		return nil, err
	}

	if message, failed := volumeaccess.Failure(repository); failed {
		return nil, errors.New(message)
	}

	name := request.Name
	if name == "" {
		name = WorktreeName(repository.Name, request.Branch, request.Ref, request.Detach, request.Orphan)
	}

	worktree := &repositoriesv1alpha1.Worktree{
		Name: name, Namespace: request.Namespace, Labels: request.Labels,
		Spec: repositoriesv1alpha1.WorktreeSpec{
			RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name},
			Branch:        request.Branch,
			ResetBranch:   request.ResetBranch,
			Ref:           request.Ref,
			Detach:        request.Detach,
			Orphan:        request.Orphan,
			NoCheckout:    request.NoCheckout,
			Lock:          request.Lock,
			LockReason:    request.LockReason,
		},
	}
	if request.StorageClass != "" || request.Size != nil || len(request.AccessModes) > 0 {
		worktree.Spec.Storage = &repositoriesv1alpha1.WorktreeStorageSpec{
			StorageClassName: request.StorageClass,
			Size:             request.Size,
			AccessModes:      append([]corev1.PersistentVolumeAccessMode(nil), request.AccessModes...),
		}
	}

	err = volumeclaim.Preflight(ctx, c.Client, worktree, volumeclaim.Worktree, 0)
	if err != nil {
		return nil, err
	}

	err = c.Create(ctx, worktree)
	if err != nil {
		return nil, fmt.Errorf("create Worktree: %w", err)
	}

	return worktree, nil
}

// Retry requests a new bootstrap attempt on a Worktree whose bootstrap failed.
// When reclone is true, the controller also replaces the unused child PVC
// without closing the Worktree admission fence.
func (c *WorktreeClient) Retry(ctx context.Context, namespace, name string, reclone bool) (*repositoriesv1alpha1.Worktree, string, error) {
	worktree := new(repositoriesv1alpha1.Worktree)

	err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, worktree)
	if err != nil {
		return nil, "", fmt.Errorf("get Worktree %q: %w", name, err)
	}

	if !worktree.DeletionTimestamp.IsZero() {
		return nil, "", fmt.Errorf("worktree %q is deleting", name)
	}

	if worktreeobj.Deferred(worktree) {
		return nil, "", fmt.Errorf("worktree %q uses deferred Workspace checkout and has no standalone bootstrap Job to retry", name)
	}

	if meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady) {
		return nil, "", fmt.Errorf("worktree %q has already completed bootstrap checkout", name)
	}

	checkout := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady)
	if checkout == nil || checkout.Reason != string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed) {
		return nil, "", fmt.Errorf("worktree %q is not in %s state", name, repositoriesv1alpha1.WorktreeReasonBootstrapFailed)
	}

	if reclone {
		if worktreeobj.MountsClosed(worktree) {
			return nil, "", fmt.Errorf("worktree %q storage admission is permanently closed and cannot be recloned", name)
		}

		state, err := worktreeobj.Decode(worktree)
		if err != nil {
			return nil, "", err
		}

		if len(state.Holders) > 0 {
			return nil, "", fmt.Errorf("worktree %q is currently held and cannot be recloned", name)
		}
	}

	retryValue := worktreeobj.FormatBootstrapRetry(uuid.NewString(), reclone)
	before := worktree.DeepCopy()

	if worktree.Annotations == nil {
		worktree.Annotations = make(map[string]string, 1)
	}

	worktree.Annotations[worktreeobj.BootstrapRetryAnnotation] = retryValue

	err = c.Patch(ctx, worktree, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	if err != nil {
		return nil, "", fmt.Errorf("request bootstrap retry on Worktree %q: %w", name, err)
	}

	return worktree, retryValue, nil
}

// Wait waits for the isolated checkout bootstrap to complete.
func (c *WorktreeClient) Wait(ctx context.Context, worktree *repositoriesv1alpha1.Worktree, output io.Writer) error {
	return c.wait(ctx, worktree, "", output)
}

// WaitForRetry waits until the controller observes retryValue and completes or
// terminally fails the retried bootstrap attempt.
func (c *WorktreeClient) WaitForRetry(ctx context.Context, worktree *repositoriesv1alpha1.Worktree, retryValue string, output io.Writer) error {
	return c.wait(ctx, worktree, retryValue, output)
}

func (c *WorktreeClient) wait(ctx context.Context, worktree *repositoriesv1alpha1.Worktree, expectedRetry string, output io.Writer) error {
	var result *repositoriesv1alpha1.Worktree

	err := wait.PollUntilContextCancel(ctx, 500*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		current := new(repositoriesv1alpha1.Worktree)

		err := c.Get(ctx, client.ObjectKeyFromObject(worktree), current)
		if err != nil {
			return false, fmt.Errorf("get Worktree: %w", err)
		}

		if expectedRetry != "" && current.Status.ObservedBootstrapRetry != expectedRetry {
			return false, nil
		}

		condition := meta.FindStatusCondition(current.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
		if condition == nil || condition.Status == metav1.ConditionUnknown {
			return false, nil
		}

		if condition.Status == metav1.ConditionFalse {
			// A Repository that waits for a user action fails its consumers
			// with the volumeaccess reason, which is not a Worktree reason.
			if repositoriesv1alpha1.WorktreeReason(condition.Reason).IsTerminal() || condition.Reason == volumeaccess.FailedReason {
				result = current
				return true, nil
			}

			return false, nil
		}

		result = current

		return true, nil
	})
	if err != nil {
		return err
	}

	if result == nil {
		return errors.New("worktree did not produce a result")
	}

	condition := meta.FindStatusCondition(result.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
	if condition.Status == metav1.ConditionFalse {
		baseErr := fmt.Errorf("worktree %q failed: %s", result.Name, condition.Message)
		if condition.Reason != string(repositoriesv1alpha1.WorktreeReasonBootstrapFailed) || result.Status.JobName == "" || (c.Kubernetes == nil && c.writeLogs == nil) {
			return baseErr
		}

		var (
			podNames []string
			logErr   error
		)
		if c.writeLogs != nil {
			podNames, logErr = c.writeLogs(ctx, result.Namespace, result.Status.JobName, output)
		} else {
			podNames, logErr = writeJobLogs(ctx, c.Kubernetes, result.Namespace, result.Status.JobName, "Worktree Bootstrap", output)
		}

		location := fmt.Sprintf("Worktree %q, Job %q", result.Name, result.Status.JobName)
		if len(podNames) > 0 {
			location += fmt.Sprintf(", Pod %q", strings.Join(podNames, `", "`))
		}

		conditionErr := fmt.Errorf("%s: %w", location, baseErr)
		if logErr != nil {
			return errors.Join(conditionErr, logErr)
		}

		return conditionErr
	}

	return nil
}
