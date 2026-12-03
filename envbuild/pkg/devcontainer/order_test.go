package devcontainer_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/devcontainer"
)

func feature(ref, id string, installsAfter []string, dependsOn ...string) devcontainer.Feature {
	meta := &devcontainer.FeatureMetadata{
		ID:            id,
		InstallsAfter: installsAfter,
	}
	if len(dependsOn) > 0 {
		meta.DependsOn = map[string]any{}
		for _, dep := range dependsOn {
			meta.DependsOn[dep] = map[string]any{}
		}
	}

	return devcontainer.Feature{
		Ref:      ref,
		Metadata: meta,
	}
}

func TestInstallOrder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		features []devcontainer.Feature
		want     []int
		wantErr  string
	}{
		{
			name: "orders by installsAfter and dependsOn",
			features: []devcontainer.Feature{
				feature("registry.example.com/features/app:1", "app", nil, testGoFeatureRef),
				feature(testGoFeatureRef, "go", []string{
					testCommonRepo,
				}),
				feature(testCommonRef, "common-utils", nil),
			},
			want: []int{
				2,
				1,
				0,
			},
		},
		{
			name: "matches a dependency by feature id",
			features: []devcontainer.Feature{
				feature(testGoFeatureRef, "go", []string{
					"common-utils",
				}),
				feature(testCommonRef, "common-utils", nil),
			},
			want: []int{
				1,
				0,
			},
		},
		{
			name: "keeps input order without dependencies and ignores unlisted ones",
			features: []devcontainer.Feature{
				feature(testGoFeatureRef, "go", []string{
					"registry.example.com/features/missing",
				}),
				feature(testCommonRef, "common-utils", nil),
				{
					Ref: "registry.example.com/features/unfetched:1",
				},
			},
			want: []int{
				0,
				1,
				2,
			},
		},
		{
			name: "orders a single feature",
			features: []devcontainer.Feature{
				feature(testGoFeatureRef, "go", nil),
			},
			want: []int{
				0,
			},
		},
		{
			name: "fails on a cycle",
			features: []devcontainer.Feature{
				feature("registry.example.com/features/a:1", "a", []string{
					"registry.example.com/features/b:1",
				}),
				feature("registry.example.com/features/b:1", "b", []string{
					"registry.example.com/features/a:1",
				}),
			},
			wantErr: "cyclic",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := devcontainer.InstallOrder(tc.features)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSortFeatures(t *testing.T) {
	t.Parallel()

	t.Run("returns features in install order", func(t *testing.T) {
		t.Parallel()

		goFeature := feature(testGoFeatureRef, "go", []string{
			testCommonRepo,
		})
		common := feature(testCommonRef, "common-utils", nil)

		sorted, err := devcontainer.SortFeatures([]devcontainer.Feature{
			goFeature,
			common,
		})
		require.NoError(t, err)
		assert.Equal(t, []devcontainer.Feature{
			common,
			goFeature,
		}, sorted)
	})
}
