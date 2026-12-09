package devcontainer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func feature(ref, id string, installsAfter []string, dependsOn ...string) Feature {
	meta := &FeatureMetadata{
		ID:            id,
		InstallsAfter: installsAfter,
	}
	if len(dependsOn) > 0 {
		meta.DependsOn = map[string]any{}
		for _, dep := range dependsOn {
			meta.DependsOn[dep] = map[string]any{}
		}
	}

	return Feature{
		Ref:      ref,
		Metadata: meta,
	}
}

func TestComputeInstallOrder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		features []Feature
		want     []int
		wantErr  string
	}{
		{
			name: "orders by installsAfter and dependsOn",
			features: []Feature{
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
			features: []Feature{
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
			features: []Feature{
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
			features: []Feature{
				feature(testGoFeatureRef, "go", nil),
			},
			want: []int{
				0,
			},
		},
		{
			name: "fails on a cycle",
			features: []Feature{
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

			got, err := ComputeInstallOrder(tc.features)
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

func TestSortByInstallOrder(t *testing.T) {
	t.Parallel()

	t.Run("returns features in install order", func(t *testing.T) {
		t.Parallel()

		goFeature := feature(testGoFeatureRef, "go", []string{
			testCommonRepo,
		})
		common := feature(testCommonRef, "common-utils", nil)

		sorted, err := SortByInstallOrder([]Feature{
			goFeature,
			common,
		}, func(f Feature) Feature {
			return f
		})
		require.NoError(t, err)
		assert.Equal(t, []Feature{
			common,
			goFeature,
		}, sorted)
	})
	t.Run("sorts items that carry a feature", func(t *testing.T) {
		t.Parallel()

		type fetched struct {
			Feature

			Dir string
		}

		goFeature := fetched{
			Feature: feature(testGoFeatureRef, "go", []string{
				testCommonRepo,
			}),
			Dir: "/tmp/features/go",
		}
		common := fetched{
			Feature: feature(testCommonRef, "common-utils", nil),
			Dir:     "/tmp/features/common-utils",
		}

		sorted, err := SortByInstallOrder([]fetched{
			goFeature,
			common,
		}, func(f fetched) Feature {
			return f.Feature
		})
		require.NoError(t, err)
		assert.Equal(t, []fetched{
			common,
			goFeature,
		}, sorted)
	})

	t.Run("fails on a cycle", func(t *testing.T) {
		t.Parallel()

		a := feature(testGoFeatureRef, "go", []string{
			testCommonRepo,
		})
		b := feature(testCommonRef, "common-utils", []string{
			"go",
		})

		_, err := SortByInstallOrder([]Feature{
			a,
			b,
		}, func(f Feature) Feature {
			return f
		})
		require.ErrorContains(t, err, "cyclic")
	})
}
