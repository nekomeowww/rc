package php

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

func TestDetector(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		files   map[string]string
		want    []detect.Result
		wantErr string
	}{
		{
			name: "reports nothing without php files",
			files: map[string]string{
				"package.json": `{}`,
			},
		},
		{
			name: "defaults the version for index.php",
			files: map[string]string{
				IndexFile: "<?php\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  IndexFile,
				},
			},
		},
		{
			name: "resolves require.php to its lowest minor",
			files: map[string]string{
				ComposerFile: `{"require":{"php":"^8.2"}}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "8.2",
					Source:  "composer.json > require > php",
				},
			},
		},
		{
			name: "reads Composer alternatives",
			files: map[string]string{
				ComposerFile: `{"require":{"php":"^7.4|^8.0"}}`,
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "7.4",
					Source:  "composer.json > require > php",
				},
			},
		},
		{
			name: "reports malformed composer.json",
			files: map[string]string{
				ComposerFile: `{`,
			},
			wantErr: "parse composer.json",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fsys := fstest.MapFS{}
			for name, body := range tc.files {
				fsys[name] = &fstest.MapFile{
					Data: []byte(body),
				}
			}

			got, err := Detector{}.Detect(t.Context(), fsys)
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
