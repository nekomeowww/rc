package repositories

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const bootstrapFailedReason = "BootstrapFailed"

// storageFailureReasons are the StorageReady reasons that stay false until the
// Repository spec or its cluster state changes. Other false reasons are
// progress, such as provisioning or waiting for an old PVC to be deleted.
var storageFailureReasons = map[string]bool{
	"VolumeClaimConflict":           true,
	"StorageClassChangeUnsupported": true,
	"VolumeShrinkUnsupported":       true,
	"CredentialNotFound":            true,
	bootstrapFailedReason:           true,
	"BootstrapJobConflict":          true,
}

// storageFailure returns the Repository's error when condition reports a
// failure that waiting cannot resolve.
func storageFailure(condition *metav1.Condition) error {
	if condition == nil || condition.Status != metav1.ConditionFalse || !storageFailureReasons[condition.Reason] {
		return nil
	}

	return fmt.Errorf("repository failed: %s", condition.Message)
}

// CloneRequest describes one Repository resource to create from a Git remote.
type CloneRequest struct {
	Namespace     string
	URL           string
	Name          string
	Ref           string
	StorageClass  string
	Size          resource.Quantity
	CredentialRef string
	// WithSubmodules initializes direct Git submodules. RecursiveSubmodules
	// implies WithSubmodules and also initializes nested submodules.
	WithSubmodules      bool
	RecursiveSubmodules bool
	// ContinueSubmodules keeps the parent checkout ready when a submodule
	// cannot be updated, instead of failing the Repository.
	ContinueSubmodules bool
	// Labels become the Repository's metadata.labels.
	Labels map[string]string
}

// RepositoryClient creates Repository resources and observes their bootstrap
// status.
type RepositoryClient struct {
	client.Client
}

// Clone creates a Repository resource. The controller performs the actual
// remote bootstrap into the Repository parent volume.
func (c *RepositoryClient) Clone(ctx context.Context, request CloneRequest) (*repositoriesv1alpha1.Repository, error) {
	derivedName, err := RepositoryName(request.URL)
	if err != nil {
		return nil, err
	}

	name := request.Name
	if name == "" {
		name = derivedName
	}

	repository := &repositoriesv1alpha1.Repository{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: request.Namespace,
			Labels:    request.Labels,
		},
		Spec: repositoriesv1alpha1.RepositorySpec{
			Remote: repositoriesv1alpha1.RepositoryRemoteSpec{
				URL: request.URL,
			},
			Ref: request.Ref,
			Storage: repositoriesv1alpha1.RepositoryStorageSpec{
				StorageClassName: request.StorageClass,
				Size:             request.Size,
			},
		},
	}
	if request.CredentialRef != "" {
		repository.Spec.Remote.CredentialRef = &repositoriesv1alpha1.RepositoryCredentialReference{
			Name: request.CredentialRef,
		}
	}

	if request.WithSubmodules || request.RecursiveSubmodules {
		repository.Spec.Submodules = &repositoriesv1alpha1.RepositorySubmodulesSpec{
			Recursive: request.RecursiveSubmodules,
		}
		if request.ContinueSubmodules {
			repository.Spec.Submodules.FailurePolicy = repositoriesv1alpha1.RepositorySubmoduleFailurePolicyContinue
		}
	}

	// A PVC still terminating after the previous Repository of this name was
	// deleted is not a conflict: the controller waits until it is gone.
	if err := volumeclaim.Preflight(ctx, c.Client, repository, volumeclaim.Repository, 0); err != nil && !volumeclaim.IsTerminating(err) {
		return nil, err
	}

	if err := c.Create(ctx, repository); err != nil {
		return nil, fmt.Errorf("create Repository: %w", err)
	}

	return repository, nil
}

// Wait waits for the Repository bootstrap Job to make the parent volume ready.
func (c *RepositoryClient) Wait(ctx context.Context, repository *repositoriesv1alpha1.Repository, _ io.Writer) error {
	var result *repositoriesv1alpha1.Repository

	err := wait.PollUntilContextCancel(ctx, 500*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		current := new(repositoriesv1alpha1.Repository)
		if err := c.Get(ctx, client.ObjectKeyFromObject(repository), current); err != nil {
			return false, fmt.Errorf("get Repository: %w", err)
		}

		condition := meta.FindStatusCondition(current.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady)
		if condition == nil || condition.Status == metav1.ConditionUnknown {
			return false, nil
		}

		if err := storageFailure(condition); err != nil {
			return false, err
		}

		if condition.Status == metav1.ConditionFalse {
			return false, nil
		}

		result = current

		return true, nil
	})
	if err != nil {
		return err
	}

	if result == nil {
		return errors.New("repository did not produce a result")
	}

	return nil
}
