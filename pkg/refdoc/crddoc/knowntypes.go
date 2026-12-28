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

package crddoc

import (
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

// Reference: https://kubernetes.io/docs/reference/kubernetes-api/
// NOTICE: the API reference pages are not versioned in their URL. They
// describe the current Kubernetes release, which is the release rc targets.
const kubernetesAPIReference = "https://kubernetes.io/docs/reference/kubernetes-api/"

const nameProperty = "name"

// knownType is a Kubernetes API type embedded in a CRD schema. Its fields are
// documented upstream, so the page links to the upstream reference instead of
// expanding them.
type knownType struct {
	name string
	url  string
	// signature lists properties that, all present together, identify the
	// type.
	signature []string
}

// NOTICE: a CRD schema does not keep the Go type name of a field, so
// embedded Kubernetes types are recognized by a set of property names that
// only that type has together. Each signature lists the properties of the
// upstream type that rc's own types do not combine.
// Reference: https://kubernetes.io/docs/reference/kubernetes-api/
var knownTypes = []knownType{
	{
		name: "PodSpec",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#PodSpec",
		signature: []string{
			"containers",
			"restartPolicy",
			"volumes",
		},
	},
	{
		name: "Container",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#Container",
		signature: []string{
			"image",
			"imagePullPolicy",
			"livenessProbe",
			"volumeMounts",
		},
	},
	{
		name: "Volume",
		url:  kubernetesAPIReference + "config-and-storage-resources/volume/",
		signature: []string{
			nameProperty,
			"emptyDir",
			"hostPath",
			"persistentVolumeClaim",
		},
	},
	{
		name: "Affinity",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#affinity",
		signature: []string{
			"nodeAffinity",
			"podAffinity",
			"podAntiAffinity",
		},
	},
	{
		name: "Toleration",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#scheduling",
		signature: []string{
			"effect",
			"key",
			"operator",
			"tolerationSeconds",
		},
	},
	{
		name: "ResourceRequirements",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#resources",
		signature: []string{
			"claims",
			"limits",
			"requests",
		},
	},
	{
		name: "EnvVar",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#environment-variables",
		signature: []string{
			nameProperty,
			"value",
			"valueFrom",
		},
	},
	{
		name: "EnvFromSource",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#environment-variables",
		signature: []string{
			"configMapRef",
			"prefix",
			"secretRef",
		},
	},
	{
		name: "VolumeMount",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#volumes-1",
		signature: []string{
			"mountPath",
			"mountPropagation",
			nameProperty,
			"subPath",
		},
	},
	{
		name: "SecurityContext",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#security-context-1",
		signature: []string{
			"allowPrivilegeEscalation",
			"capabilities",
			"privileged",
			"readOnlyRootFilesystem",
		},
	},
	{
		name: "PodSecurityContext",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#security-context",
		signature: []string{
			"fsGroup",
			"runAsGroup",
			"runAsUser",
			"supplementalGroups",
		},
	},
	{
		name: "PersistentVolumeClaimSpec",
		url:  kubernetesAPIReference + "config-and-storage-resources/persistent-volume-claim-v1/#PersistentVolumeClaimSpec",
		signature: []string{
			"accessModes",
			"dataSource",
			"dataSourceRef",
			"selector",
		},
	},
	{
		name: "Probe",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#Probe",
		signature: []string{
			"exec",
			"httpGet",
			"initialDelaySeconds",
			"tcpSocket",
		},
	},
	{
		name: "TopologySpreadConstraint",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#scheduling",
		signature: []string{
			"maxSkew",
			"topologyKey",
			"whenUnsatisfiable",
		},
	},
	{
		name: "PodResourceClaim",
		url:  kubernetesAPIReference + "workload-resources/pod-v1/#resources",
		signature: []string{
			nameProperty,
			"resourceClaimName",
			"resourceClaimTemplateName",
		},
	},
	{
		name: "LabelSelector",
		url:  kubernetesAPIReference + "common-definitions/label-selector/",
		signature: []string{
			"matchExpressions",
			"matchLabels",
		},
	},
	{
		name: "Condition",
		url:  "https://pkg.go.dev/k8s.io/apimachinery/pkg/apis/meta/v1#Condition",
		signature: []string{
			"lastTransitionTime",
			"message",
			"observedGeneration",
			"reason",
			"status",
			"type",
		},
	},
}

func matchKnownType(schema *apiextensionsv1.JSONSchemaProps) (knownType, bool) {
	if schema.Type != objectType || len(schema.Properties) == 0 {
		return knownType{}, false
	}

	for _, known := range knownTypes {
		matched := true

		for _, property := range known.signature {
			if _, ok := schema.Properties[property]; !ok {
				matched = false

				break
			}
		}

		if matched {
			return known, true
		}
	}

	return knownType{}, false
}
