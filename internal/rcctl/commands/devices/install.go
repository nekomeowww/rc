/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package devices

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/internal/rcctl/progress"
	"github.com/nekomeowww/rc/pkg/deviceproto"
)

func newInstallCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var (
		endpoint string
		bundleID string
		launch   bool
	)

	cmd := &cobra.Command{
		Use:   "install NAME APP_PATH_OR_URL",
		Short: "Install an app (.app/.ipa/.apk or URL) onto a running Device in one step",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, target := args[0], args[1]

			clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
			if err != nil {
				return fmt.Errorf("connect to cluster: %w", err)
			}

			var dev devicesv1alpha1.Device

			err = clusterClient.Kube.Get(cmd.Context(), types.NamespacedName{Namespace: namespace, Name: name}, &dev)
			if err != nil {
				return fmt.Errorf("get Device %s/%s: %w", namespace, name, err)
			}

			var token string

			if dev.Status.AccessTokenSecretName != "" {
				var sec corev1.Secret

				err := clusterClient.Kube.Get(cmd.Context(), types.NamespacedName{
					Namespace: namespace,
					Name:      dev.Status.AccessTokenSecretName,
				}, &sec)
				if err != nil {
					return fmt.Errorf("get Device token Secret %s/%s: %w", namespace, dev.Status.AccessTokenSecretName, err)
				}

				token = strings.TrimSpace(string(sec.Data[deviceproto.AccessTokenSecretKey]))
			}

			baseURL := strings.TrimSpace(endpoint)
			if baseURL == "" {
				controlPort := dev.Status.ControlPort
				if controlPort <= 0 {
					controlPort = deviceproto.DefaultControlPort
				}

				baseURL = fmt.Sprintf("http://127.0.0.1:%d", controlPort)
			}

			indicator := progress.Start(cmd.ErrOrStderr(), fmt.Sprintf("Installing %s onto %s...", filepath.Base(target), name))
			defer indicator.Stop()

			protoClient := deviceproto.NewClient(baseURL, deviceproto.WithToken(token))

			var resp *deviceproto.InstallAppResponse
			if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
				resp, err = protoClient.InstallApp(cmd.Context(), deviceproto.InstallAppRequest{
					SourceURL: target,
					BundleID:  bundleID,
					Launch:    launch,
				})
			} else {
				file, openErr := os.Open(target)
				if openErr != nil {
					return fmt.Errorf("open app bundle %s: %w", target, openErr)
				}
				defer func() { _ = file.Close() }()

				resp, err = protoClient.UploadAndInstallApp(cmd.Context(), deviceproto.UploadInstallRequest{
					Filename: filepath.Base(target),
					Body:     file,
					BundleID: bundleID,
					Launch:   launch,
				})
			}

			if err != nil {
				return fmt.Errorf("install app onto %s: %w", name, err)
			}

			indicator.Stop()

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Installed onto %s (bundleID=%s, launched=%t)\n", name, resp.BundleID, resp.Launched)

			return nil
		},
	}

	cmd.Flags().StringVar(&endpoint, "endpoint", "", "Device control HTTP endpoint (defaults to http://127.0.0.1:<controlPort>)")
	cmd.Flags().StringVar(&bundleID, "bundle-id", "", "Application bundle/package ID for optional immediate launch")
	cmd.Flags().BoolVar(&launch, "launch", false, "Launch the application immediately after installing")

	return cmd
}
