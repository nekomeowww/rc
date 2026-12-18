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

	resourceClaims, err := parseResourceClaims(options.ResourceClaims)
	if err != nil {
		return ResolvedRuntimePod{}, err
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

func parseResourceClaims(items []string) ([]corev1.PodResourceClaim, error) {
	if len(items) == 0 {
		return nil, nil
	}

	claims := make([]corev1.PodResourceClaim, 0, len(items))
	seen := make(map[string]struct{}, len(items))

	for _, raw := range items {
		claim, err := parseResourceClaim(raw)
		if err != nil {
			return nil, err
		}

		if _, exists := seen[claim.Name]; exists {
			return nil, fmt.Errorf("--resource-claim name %q is given more than once", claim.Name)
		}

		seen[claim.Name] = struct{}{}
		claims = append(claims, claim)
	}

	return claims, nil
}

func parseResourceClaim(raw string) (corev1.PodResourceClaim, error) {
	var (
		name         string
		templateName string
		claimName    string
	)

	if strings.Contains(raw, ",") {
		seenKeys := make(map[string]struct{}, 2)

		for part := range strings.SplitSeq(raw, ",") {
			key, value, found := strings.Cut(part, "=")
			if !found || key == "" || value == "" {
				return corev1.PodResourceClaim{}, fmt.Errorf("invalid --resource-claim %q: use NAME=TEMPLATE, name=NAME,template=TEMPLATE, or name=NAME,claim=CLAIM", raw)
			}

			if _, exists := seenKeys[key]; exists {
				return corev1.PodResourceClaim{}, fmt.Errorf("invalid --resource-claim %q: duplicate key %q", raw, key)
			}

			seenKeys[key] = struct{}{}

			switch key {
			case "name":
				name = value
			case "template":
				templateName = value
			case "claim":
				claimName = value
			default:
				return corev1.PodResourceClaim{}, fmt.Errorf("invalid --resource-claim %q: unsupported key %q (expected name, template, or claim)", raw, key)
			}
		}

		if name == "" {
			return corev1.PodResourceClaim{}, fmt.Errorf("invalid --resource-claim %q: name is required", raw)
		}

		if (templateName == "") == (claimName == "") {
			return corev1.PodResourceClaim{}, fmt.Errorf("invalid --resource-claim %q: set exactly one of template or claim", raw)
		}
	} else {
		var found bool

		name, templateName, found = strings.Cut(raw, "=")
		if !found || name == "" || templateName == "" {
			return corev1.PodResourceClaim{}, fmt.Errorf("invalid --resource-claim %q: use NAME=TEMPLATE, name=NAME,template=TEMPLATE, or name=NAME,claim=CLAIM", raw)
		}
	}

	if problems := validation.IsDNS1123Label(name); len(problems) > 0 {
		return corev1.PodResourceClaim{}, fmt.Errorf("invalid --resource-claim %q: invalid claim name %q: %s", raw, name, strings.Join(problems, "; "))
	}

	if templateName != "" {
		if problems := validation.IsDNS1123Subdomain(templateName); len(problems) > 0 {
			return corev1.PodResourceClaim{}, fmt.Errorf("invalid --resource-claim %q: invalid template name %q: %s", raw, templateName, strings.Join(problems, "; "))
		}

		return corev1.PodResourceClaim{
			Name:                      name,
			ResourceClaimTemplateName: ptr.To(templateName),
		}, nil
	}

	if problems := validation.IsDNS1123Subdomain(claimName); len(problems) > 0 {
		return corev1.PodResourceClaim{}, fmt.Errorf("invalid --resource-claim %q: invalid claim reference %q: %s", raw, claimName, strings.Join(problems, "; "))
	}

	return corev1.PodResourceClaim{
		Name:              name,
		ResourceClaimName: ptr.To(claimName),
	}, nil
}
