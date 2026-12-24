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

package devicectrl

import (
	"context"
	"slices"
	"strings"

	"golang.org/x/exp/collection/set"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// definitionRefIndex finds the Devices that reference a DeviceDefinition.
var definitionRefIndex = reconcilex.FieldIndex[*devicesv1alpha1.Device]{
	Field: "spec.definitionRef.name",
	Extract: func(dev *devicesv1alpha1.Device) []string {
		if dev.Spec.DefinitionRef.Name == "" {
			return nil
		}

		return []string{dev.Spec.DefinitionRef.Name}
	},
}

// runtimeDefinitionIndex finds the Devices that recorded a RuntimeDefinition
// in status.runtime, as applied or skipped (ADR 0016).
var runtimeDefinitionIndex = reconcilex.FieldIndex[*devicesv1alpha1.Device]{
	Field: "status.runtime.definitions",
	Extract: func(dev *devicesv1alpha1.Device) []string {
		recorded := dev.Status.Runtime
		if recorded == nil {
			return nil
		}

		var names []string
		if recorded.Definition != nil {
			names = append(names, recorded.Definition.Name)
		}

		for _, skipped := range recorded.Skipped {
			names = append(names, skipped.Name)
		}

		slices.Sort(names)

		return slices.Compact(names)
	},
}

// runtimeDefinitionMapper enqueues the Devices a RuntimeDefinition change can
// affect: those that recorded it, through runtimeDefinitionIndex, and those
// its namespace selector can select. An update passes the old and the new
// object, so narrowing a selector still wakes the Devices it selected.
//
// NOTICE: the namespace selector is the only part of `match` that a cached
// list can filter on; runtimeClasses and `when` are evaluated by the
// resolver. A selector without namespaces, or with a glob, can select a
// Device in any namespace, so it lists all Devices from the cache.
func runtimeDefinitionMapper(reader client.Reader) func(context.Context, ...*configsv1alpha1.RuntimeDefinition) []ctrl.Request {
	return func(ctx context.Context, defs ...*configsv1alpha1.RuntimeDefinition) []ctrl.Request {
		keys := make(set.Set[client.ObjectKey])

		add := func(selects func(namespace string) bool, opts ...client.ListOption) {
			var list devicesv1alpha1.DeviceList

			err := reader.List(ctx, &list, opts...)
			if err != nil {
				log.FromContext(ctx).Error(err, "Could not list Devices for RuntimeDefinition")
				return
			}

			for i := range list.Items {
				if selects(list.Items[i].Namespace) {
					keys.Insert(client.ObjectKeyFromObject(&list.Items[i]))
				}
			}
		}

		for _, def := range defs {
			all := func(string) bool { return true }
			add(all, runtimeDefinitionIndex.Matching(def.Name))

			namespaces := def.Spec.Match.Namespaces
			if len(namespaces) > 0 && !slices.ContainsFunc(namespaces, hasGlob) {
				for _, ns := range namespaces {
					add(all, client.InNamespace(ns))
				}

				continue
			}

			add(func(ns string) bool { return managerconfig.MatchesAnyGlob(ns, namespaces) })
		}

		requests := make([]ctrl.Request, 0, len(keys))
		for key := range keys {
			requests = append(requests, ctrl.Request{NamespacedName: key})
		}

		return requests
	}
}

// conflictReasons are the condition reasons a Device reports while another
// owner controls a child name it needs: the state PVC, the Service, or the
// GPU ResourceClaimTemplate.
var conflictReasons = []string{
	reasonStorageConflict,
	reasonServiceConflict,
	reasonGPUTemplate,
}

// conflictedDevicesMapper enqueues the Devices in the namespace of a PVC,
// Service, or ResourceClaimTemplate that report an ownership conflict, when
// the object is not controlled by a Device. The Owns handlers enqueue only
// the controller owner, so without this watch the deletion or release of a
// conflicting object would wake its owner and never the waiting Device.
func conflictedDevicesMapper(reader client.Reader) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []ctrl.Request {
		if owner := metav1.GetControllerOf(obj); owner != nil &&
			owner.Kind == "Device" &&
			owner.APIVersion == devicesv1alpha1.GroupVersion.String() {
			return nil
		}

		var list devicesv1alpha1.DeviceList

		err := reader.List(ctx, &list, client.InNamespace(obj.GetNamespace()))
		if err != nil {
			log.FromContext(ctx).Error(err, "Could not list Devices for a conflicting object", "name", obj.GetName())
			return nil
		}

		var requests []ctrl.Request

		for i := range list.Items {
			dev := &list.Items[i]
			if slices.ContainsFunc(dev.Status.Conditions, func(c metav1.Condition) bool { return slices.Contains(conflictReasons, c.Reason) }) {
				requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dev)})
			}
		}

		return requests
	}
}

// workspaceDevicesMapper enqueues the Devices that attach to, or still
// record, the Workspace of a Workspace devices Secret. The Secret is shared
// by those Devices and has no controller owner, so the Owns handler never
// maps it.
func workspaceDevicesMapper(reader client.Reader) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []ctrl.Request {
		workspace := obj.GetLabels()[deviceobj.LabelWorkspaceDevices]
		if workspace == "" {
			return nil
		}

		var list devicesv1alpha1.DeviceList

		err := reader.List(ctx, &list, client.InNamespace(obj.GetNamespace()))
		if err != nil {
			log.FromContext(ctx).Error(err, "Could not list Devices for a Workspace devices Secret", "name", obj.GetName())
			return nil
		}

		var requests []ctrl.Request

		for i := range list.Items {
			dev := &list.Items[i]

			attached := slices.ContainsFunc(dev.Spec.Attachments, func(att devicesv1alpha1.DeviceWorkspaceAttachment) bool {
				return att.WorkspaceName == workspace
			})
			if attached || slices.Contains(dev.Status.AttachedWorkspaces, workspace) {
				requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dev)})
			}
		}

		return requests
	}
}

// hasGlob reports whether pattern uses path.Match syntax, including the
// backslash escape, so it cannot be looked up as a literal namespace.
func hasGlob(pattern string) bool {
	return strings.ContainsAny(pattern, `*?[\`)
}
