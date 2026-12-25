package repositories

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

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

// bootstrapFailedReason is the Ready reason of a Worktree whose bootstrap
// checkout failed.
const bootstrapFailedReason = "BootstrapFailed"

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

// Wait waits for the isolated checkout bootstrap to complete.
func (c *WorktreeClient) Wait(ctx context.Context, worktree *repositoriesv1alpha1.Worktree, output io.Writer) error {
	var result *repositoriesv1alpha1.Worktree

	err := wait.PollUntilContextCancel(ctx, 500*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		current := new(repositoriesv1alpha1.Worktree)

		err := c.Get(ctx, client.ObjectKeyFromObject(worktree), current)
		if err != nil {
			return false, fmt.Errorf("get Worktree: %w", err)
		}

		condition := meta.FindStatusCondition(current.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady)
		if condition == nil || condition.Status == metav1.ConditionUnknown {
			return false, nil
		}

		if condition.Status == metav1.ConditionFalse {
			switch condition.Reason {
			// Planner rejections of immutable Worktree input cannot recover.
			case worktreeobj.SizeTooSmall, worktreeobj.StorageInvalid,
				"RepositoryNotFound", volumeaccess.FailedReason, "VolumeClaimConflict", "VolumeClaimSpecChanged", "VolumeClaimLost", bootstrapFailedReason, "BootstrapJobConflict":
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
		if condition.Reason != bootstrapFailedReason || result.Status.JobName == "" || (c.Kubernetes == nil && c.writeLogs == nil) {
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
