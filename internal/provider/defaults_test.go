// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"

	"github.com/openeverest/provider-valkey/internal/common"
)

const topologiesDir = "../../definition/topologies"

// topologyDefinition is the part of a definition/topologies/<name>/topology.yaml
// the defaults are read from.
type topologyDefinition struct {
	Config struct {
		Components map[string]struct {
			Defaults *corev1alpha1.ComponentSpec `json:"defaults"`
		} `json:"components"`
	} `json:"config"`
	UI map[string]any `json:"ui"`
}

// formDefaults returns the defaultValue of every form field of a topology
// that has one, by path, as a string with the field's unit.
func formDefaults(t *testing.T, ui map[string]any) map[string]string {
	t.Helper()
	defaults := map[string]string{}
	var walk func(any)
	walk = func(node any) {
		switch n := node.(type) {
		case map[string]any:
			if path, ok := n["path"].(string); ok {
				params, _ := n["fieldParams"].(map[string]any)
				if v, ok := params["defaultValue"]; ok {
					unit, _ := params["unit"].(string)
					switch v := v.(type) {
					case float64:
						defaults[path] = strconv.FormatFloat(v, 'f', -1, 64) + unit
					case string:
						defaults[path] = v + unit
					}
				}
			}
			for _, v := range n {
				walk(v)
			}
		case []any:
			for _, v := range n {
				walk(v)
			}
		}
	}
	walk(ui)
	return defaults
}

// assertQuantity checks that a form default, in the field's unit, is the
// quantity want.
func assertQuantity(t *testing.T, want resource.Quantity, form map[string]string, path string) {
	t.Helper()
	got, ok := form[path]
	if !assert.True(t, ok, "%s has no defaultValue", path) {
		return
	}
	q, err := resource.ParseQuantity(got)
	if assert.NoError(t, err, path) {
		assert.Zero(t, want.Cmp(q), "%s defaults to %s, want %s", path, got, want.String())
	}
}

// The values a field the Instance leaves out gets are the same in the Go
// fallbacks, the defaults: blocks of the topologies and the create form, and
// the parameter schema (spec 015, §4.13).
func TestGoFallbacksMatchTopologyDefaults(t *testing.T) {
	topologies := []string{common.TopologyCluster, common.TopologyReplication}
	for _, name := range topologies {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(topologiesDir, name, "topology.yaml"))
			require.NoError(t, err)
			var def topologyDefinition
			require.NoError(t, yaml.Unmarshal(data, &def))

			// The defaults: blocks, strictly: they are partial ComponentSpecs.
			var strict struct {
				Config struct {
					Components map[string]struct {
						Defaults json.RawMessage `json:"defaults"`
					} `json:"components"`
				} `json:"config"`
			}
			require.NoError(t, yaml.Unmarshal(data, &strict))
			for component, c := range strict.Config.Components {
				var spec corev1alpha1.ComponentSpec
				require.NoError(t, yaml.UnmarshalStrict(c.Defaults, &spec), "%s defaults", component)
			}

			engine := def.Config.Components[common.ComponentEngine].Defaults
			require.NotNil(t, engine, "engine defaults")
			require.NotNil(t, engine.Replicas)
			assert.Equal(t, defaultReplicasPerShard, *engine.Replicas)
			require.NotNil(t, engine.Resources)
			assert.True(t, equality.Semantic.DeepEqual(defaultEngineResources, *engine.Resources),
				"engine resources = %+v, want %+v", *engine.Resources, defaultEngineResources)
			require.NotNil(t, engine.Storage)
			assert.Zero(t, defaultEngineStorage.Cmp(engine.Storage.Size), "engine storage = %s", engine.Storage.Size.String())
			assert.Nil(t, engine.Storage.StorageClass, "storageClass is never defaulted")
			require.NotNil(t, engine.SchedulingPolicy)
			assert.True(t, equality.Semantic.DeepEqual(defaultSchedulingPolicy(), engine.SchedulingPolicy),
				"engine schedulingPolicy = %+v, want %+v", engine.SchedulingPolicy, defaultSchedulingPolicy())

			monitoring := def.Config.Components[common.ComponentMonitoring].Defaults
			require.NotNil(t, monitoring, "monitoring defaults")
			require.NotNil(t, monitoring.Resources)
			assert.True(t, equality.Semantic.DeepEqual(defaultExporterResources, *monitoring.Resources),
				"monitoring resources = %+v, want %+v", *monitoring.Resources, defaultExporterResources)

			// Limits only: Kubernetes sets the requests to them.
			assert.Empty(t, engine.Resources.Requests)
			assert.Empty(t, monitoring.Resources.Requests)
			form := formDefaults(t, def.UI)
			for path := range form {
				assert.NotContains(t, path, ".resources.requests.", "the form defaults limits only")
			}
			assert.Equal(t, strconv.Itoa(int(defaultReplicasPerShard)), form["spec.components.engine.replicas"])
			assertQuantity(t, defaultEngineResources.Limits[corev1.ResourceCPU], form, "spec.components.engine.resources.limits.cpu")
			assertQuantity(t, defaultEngineResources.Limits[corev1.ResourceMemory], form, "spec.components.engine.resources.limits.memory")
			assertQuantity(t, defaultEngineStorage, form, "spec.components.engine.storage.size")
			assertQuantity(t, defaultExporterResources.Limits[corev1.ResourceCPU], form, "spec.components.monitoring.resources.limits.cpu")
			assertQuantity(t, defaultExporterResources.Limits[corev1.ResourceMemory], form, "spec.components.monitoring.resources.limits.memory")
			if name == common.TopologyCluster {
				assert.Equal(t, strconv.Itoa(defaultClusterShards), form["spec.topology.parameters.numShards"])
			} else {
				assert.NotContains(t, form, "spec.topology.parameters.numShards")
			}
		})
	}

	t.Run("numShards schema default", func(t *testing.T) {
		spec := generatedProviderSpec(t)
		params := spec.Topologies[common.TopologyCluster].ParametersSchema
		require.NotNil(t, params)
		require.NotNil(t, params.OpenAPIV3Schema)
		numShards, ok := params.OpenAPIV3Schema.Properties["numShards"]
		require.True(t, ok)
		require.NotNil(t, numShards.Default)
		assert.JSONEq(t, strconv.Itoa(defaultClusterShards), string(numShards.Default.Raw))
	})
}
