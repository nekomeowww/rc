package command

import (
	"fmt"
	"strings"

	"github.com/spf13/pflag"
	corev1 "k8s.io/api/core/v1"
	apivalidation "k8s.io/apimachinery/pkg/api/validation"
	metav1validation "k8s.io/apimachinery/pkg/apis/meta/v1/validation"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
)

// RuntimePodOptions holds flags that apply only to the Workspace runtime Pod:
// extra labels and annotations, its PriorityClass, its RuntimeClass, and DRA
// ResourceClaims.
type RuntimePodOptions struct {
	Labels           []string
	Annotations      []string
	PriorityClass    string
	RuntimeClassName string
	ResourceClaims   []string
}

// ResolvedRuntimePod holds the validated runtime Pod settings resolved from
// RuntimePodOptions.
type ResolvedRuntimePod struct {
	PodMetadata       *workspacesv1alpha1.WorkspacePodMetadata
	PriorityClassName string
	RuntimeClassName  *string
	ResourceClaims    []corev1.PodResourceClaim
}

// AddFlags exposes runtime Pod metadata, priority, RuntimeClass, and DRA
// ResourceClaims for Workspace creation.
func (options *RuntimePodOptions) AddFlags(flags *pflag.FlagSet) {
	flags.StringArrayVar(&options.Labels, "pod-label", nil, "Runtime Pod label (key=value); repeatable; rc.ayaka.io keys are reserved")
	flags.StringArrayVar(&options.Annotations, "pod-annotation", nil, "Runtime Pod annotation (key=value); repeatable; rc.ayaka.io keys are reserved")
	flags.StringVar(&options.PriorityClass, "priority-class", "", "PriorityClass for the runtime Pod")
	flags.StringVar(&options.RuntimeClassName, "runtime-class", "", "RuntimeClass for the runtime Pod")
	flags.StringArrayVar(&options.ResourceClaims, "resource-claim", nil, "DRA PodResourceClaim (NAME=TEMPLATE, name=NAME,template=TEMPLATE, or name=NAME,claim=CLAIM); repeatable")
}

// Resolve validates the flags before connecting to the cluster. It leaves
// PodMetadata, RuntimeClassName, and ResourceClaims nil when their flags are
// omitted.
func (options *RuntimePodOptions) Resolve() (ResolvedRuntimePod, error) {
	labels, err := parsePodMetadataPairs("--pod-label", options.Labels)
	if err != nil {
		return ResolvedRuntimePod{}, err
	}

	annotations, err := parsePodMetadataPairs("--pod-annotation", options.Annotations)
	if err != nil {
		return ResolvedRuntimePod{}, err
	}

	if errs := metav1validation.ValidateLabels(labels, field.NewPath("--pod-label")); len(errs) > 0 {
		return ResolvedRuntimePod{}, fmt.Errorf("validate pod labels: %w", errs.ToAggregate())
	}

	if errs := apivalidation.ValidateAnnotations(annotations, field.NewPath("--pod-annotation")); len(errs) > 0 {
		return ResolvedRuntimePod{}, fmt.Errorf("validate pod annotations: %w", errs.ToAggregate())
	}

	if options.PriorityClass != "" {
		if problems := validation.IsDNS1123Subdomain(options.PriorityClass); len(problems) > 0 {
			return ResolvedRuntimePod{}, fmt.Errorf("invalid --priority-class %q: %s", options.PriorityClass, strings.Join(problems, "; "))
		}
	}

	var runtimeClassName *string
	if options.RuntimeClassName != "" {
		if problems := validation.IsDNS1123Subdomain(options.RuntimeClassName); len(problems) > 0 {
			return ResolvedRuntimePod{}, fmt.Errorf("invalid --runtime-class %q: %s", options.RuntimeClassName, strings.Join(problems, "; "))
		}

		runtimeClassName = ptr.To(options.RuntimeClassName)
	}

	resourceClaims, err := resourceclaim.ParseList(options.ResourceClaims)
	if err != nil {
		return ResolvedRuntimePod{}, fmt.Errorf("invalid --resource-claim: %w", err)
	}

	var metadata *workspacesv1alpha1.WorkspacePodMetadata
	if len(labels) > 0 || len(annotations) > 0 {
		metadata = new(workspacesv1alpha1.WorkspacePodMetadata)
		if len(labels) > 0 {
			metadata.Labels = labels
		}

		if len(annotations) > 0 {
			metadata.Annotations = annotations
		}
	}

	return ResolvedRuntimePod{
		PodMetadata:       metadata,
		PriorityClassName: options.PriorityClass,
		RuntimeClassName:  runtimeClassName,
		ResourceClaims:    resourceClaims,
	}, nil
}

func parsePodMetadataPairs(flag string, items []string) (map[string]string, error) {
	result := make(map[string]string, len(items))

	for _, item := range items {
		key, value, found := strings.Cut(item, "=")
		if !found || key == "" {
			return nil, fmt.Errorf("invalid %s %q: use key=value", flag, item)
		}

		if workspacesv1alpha1.IsReservedPodMetadataKey(key) {
			return nil, fmt.Errorf("invalid %s %q: keys with an %s prefix are reserved for rc", flag, item, workspacesv1alpha1.ReservedPodMetadataDomain)
		}

		if _, exists := result[key]; exists {
			return nil, fmt.Errorf("%s key %q is given more than once", flag, key)
		}

		result[key] = value
	}

	return result, nil
}
