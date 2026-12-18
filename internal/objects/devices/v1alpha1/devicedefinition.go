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
	"k8s.io/apimachinery/pkg/util/validation/field"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
)

func ValidateDeviceDefinitionSpec(spec *devicesv1alpha1.DeviceDefinitionSpec) field.ErrorList {
	errs := make(field.ErrorList, 0, len(spec.Assets)+len(spec.Endpoints)+1)

	specPath := field.NewPath("spec")
	errs = append(errs, spec.Driver.ValidateRequired(specPath.Child("driver"))...)
	errs = append(errs, devicedef.ValidateAssets(specPath.Child("assets"), spec.Assets)...)
	errs = append(errs, devicedef.ValidateEndpoints(specPath.Child("endpoints"), spec.Endpoints)...)

	return errs
}
