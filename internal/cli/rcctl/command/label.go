package command

import (
	"fmt"

	"github.com/spf13/pflag"
	metav1validation "k8s.io/apimachinery/pkg/apis/meta/v1/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// LabelOptions holds the repeatable --label flag that sets metadata.labels on
// the object a create command makes.
type LabelOptions struct {
	Labels []string
}

// AddFlags exposes --label and its -l shorthand.
func (options *LabelOptions) AddFlags(flags *pflag.FlagSet) {
	flags.StringArrayVarP(&options.Labels, "label", "l", nil, "Label (key=value) for the created object; repeatable; rc.ayaka.io keys are reserved")
}

// Resolve validates the flags before connecting to the cluster. It returns nil
// when no label was given.
func (options *LabelOptions) Resolve() (map[string]string, error) {
	labels, err := parsePodMetadataPairs("--label", options.Labels)
	if err != nil {
		return nil, err
	}

	if errs := metav1validation.ValidateLabels(labels, field.NewPath("--label")); len(errs) > 0 {
		return nil, fmt.Errorf("validate labels: %w", errs.ToAggregate())
	}

	if len(labels) == 0 {
		return nil, nil
	}

	return labels, nil
}
