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
	"testing"

	"github.com/stretchr/testify/assert"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

func objectWith(names ...string) *apiextensionsv1.JSONSchemaProps {
	properties := make(map[string]apiextensionsv1.JSONSchemaProps)
	for _, name := range names {
		properties[name] = apiextensionsv1.JSONSchemaProps{
			Type: "string",
		}
	}

	return &apiextensionsv1.JSONSchemaProps{
		Type:       "object",
		Properties: properties,
	}
}

func TestMatchKnownType(t *testing.T) {
	t.Parallel()

	t.Run("recognizes a Toleration", func(t *testing.T) {
		t.Parallel()

		known, ok := matchKnownType(objectWith("effect", "key", "operator", "tolerationSeconds", "value"))
		assert.True(t, ok)
		assert.Equal(t, "Toleration", known.name)
	})

	t.Run("does not match a partial signature", func(t *testing.T) {
		t.Parallel()

		_, ok := matchKnownType(objectWith("key", "operator"))
		assert.False(t, ok)
	})

	t.Run("does not match a non-object", func(t *testing.T) {
		t.Parallel()

		_, ok := matchKnownType(&apiextensionsv1.JSONSchemaProps{
			Type: "string",
		})
		assert.False(t, ok)
	})
}
