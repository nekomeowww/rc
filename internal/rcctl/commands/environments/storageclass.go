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

package environments

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	"golang.org/x/exp/collection/set"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// The annotations that mark the cluster's default StorageClass.
//
// Permalink: https://github.com/kubernetes/kubernetes/blob/v1.33.0/pkg/apis/storage/util/helpers.go#L23-L27
// Reference: https://kubernetes.io/docs/tasks/administer-cluster/change-default-storage-class/
const (
	defaultStorageClassAnnotation     = "storageclass.kubernetes.io/is-default-class"
	betaDefaultStorageClassAnnotation = "storageclass.beta.kubernetes.io/is-default-class"
)

// resolveDefaultStorageClass returns the cluster's default StorageClass when
// it can clone volumes. It fails, naming the StorageClasses that can, when
// there is no default, several, or one that cannot.
//
// NOTICE: Kubernetes does not say whether a StorageClass can clone a PVC;
// the CSI driver reports CLONE_VOLUME only to its own controller. A class
// whose provisioner is a registered CSIDriver is the closest observable
// sign, and classes of in-tree and external non-CSI provisioners, such as
// rancher.io/local-path, cannot clone. A CSI driver without CLONE_VOLUME
// still passes; its clones then stay Pending and the controller reports it.
// See docs/content/en/guide/deploy/installation.md, "Cluster prerequisites".
func resolveDefaultStorageClass(ctx context.Context, clientset kubernetes.Interface) (string, error) {
	classes, err := clientset.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("list StorageClasses to choose one; pass --storage-class: %w", err)
	}

	drivers, err := clientset.StorageV1().CSIDrivers().List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("list CSIDrivers to choose a StorageClass; pass --storage-class: %w", err)
	}

	csiDrivers := set.Of(lo.Map(drivers.Items, func(driver storagev1.CSIDriver, _ int) string {
		return driver.Name
	})...)
	candidates := lo.FilterMap(classes.Items, func(class storagev1.StorageClass, _ int) (string, bool) {
		return class.Name, csiDrivers.Contains(class.Provisioner)
	})
	slices.Sort(candidates)

	defaults := lo.Filter(classes.Items, func(class storagev1.StorageClass, _ int) bool {
		return class.Annotations[defaultStorageClassAnnotation] == "true" || class.Annotations[betaDefaultStorageClassAnnotation] == "true"
	})

	choose := "pass --storage-class with one of: " + strings.Join(candidates, ", ")
	if len(candidates) == 0 {
		choose = "no StorageClass is provisioned by a CSI driver; install a CSI driver that can clone volumes and pass --storage-class"
	}

	switch {
	case len(defaults) == 0:
		return "", errors.New("--storage-class is not set and the cluster has no default StorageClass; " + choose)
	case len(defaults) > 1:
		names := lo.Map(defaults, func(class storagev1.StorageClass, _ int) string {
			return class.Name
		})
		slices.Sort(names)

		return "", fmt.Errorf("--storage-class is not set and the cluster has several default StorageClasses (%s); %s", strings.Join(names, ", "), choose)
	case !csiDrivers.Contains(defaults[0].Provisioner):
		return "", fmt.Errorf("--storage-class is not set and the default StorageClass %q cannot clone volumes: its provisioner %s is not a CSI driver; %s",
			defaults[0].Name, defaults[0].Provisioner, choose)
	default:
		return defaults[0].Name, nil
	}
}
