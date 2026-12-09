package java

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

const testPOM = "pom.xml"

func TestDetector(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		files   map[string]string
		want    []detect.Result
		wantErr string
	}{
		{
			name: "reports nothing without java files",
			files: map[string]string{
				"package.json": `{}`,
			},
		},
		{
			name: "reports maven for a pom.xml",
			files: map[string]string{
				testPOM: "<project/>",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  testPOM,
				},
				{
					Group:   detect.GroupTool,
					Name:    MavenName,
					Version: DefaultMavenVersion,
					Source:  testPOM,
				},
			},
		},
		{
			name: "reads the Gradle wrapper version",
			files: map[string]string{
				"gradlew":         "#!/bin/sh\n",
				GradleWrapperFile: "distributionUrl=https\\://services.gradle.org/distributions/gradle-8.10.2-bin.zip\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: DefaultVersion,
					Source:  "gradlew",
				},
				{
					Group:   detect.GroupTool,
					Name:    GradleName,
					Version: "8",
					Source:  GradleWrapperFile,
				},
			},
		},
		{
			name: "uses JDK 8 for Gradle 5",
			files: map[string]string{
				"build.gradle":    "",
				GradleWrapperFile: "distributionUrl=https\\://services.gradle.org/distributions/gradle-5.6.4-all.zip\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "8",
					Source:  GradleWrapperFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    GradleName,
					Version: "5",
					Source:  GradleWrapperFile,
				},
			},
		},
		{
			name: "prefers .java-version",
			files: map[string]string{
				testPOM:     "",
				VersionFile: "17\n",
				SDKManFile:  "java=21.0.5-tem\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "17",
					Source:  VersionFile,
				},
				{
					Group:   detect.GroupTool,
					Name:    MavenName,
					Version: DefaultMavenVersion,
					Source:  testPOM,
				},
			},
		},
		{
			name: "reads the .sdkmanrc java major",
			files: map[string]string{
				SDKManFile: "# sdk env\njava=21.0.5-tem\n",
			},
			want: []detect.Result{
				{
					Group:   detect.GroupTool,
					Name:    Name,
					Version: "21",
					Source:  ".sdkmanrc > java",
				},
			},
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
