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
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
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

// One value per field (spec 015): the shape an Instance that leaves it out
// gets is the same in the Go fallbacks, the defaults: blocks and the default
// preset of each topology, and the create form pre-fills the default preset,
// capacity included. Capacity has no default: the defaults: blocks carry the
// shape only. The default presets keep the data in memory, with
// storage.type Ephemeral, so the form pre-selects Ephemeral and no disk.
// The exporter's form pre-fill is its documented constant.
func TestShapeDefaultsMatchTopologiesAndPresets(t *testing.T) {
	presets := defaultPresets(t)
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
				if len(c.Defaults) == 0 {
					continue
				}
				var spec corev1alpha1.ComponentSpec
				require.NoError(t, yaml.UnmarshalStrict(c.Defaults, &spec), "%s defaults", component)
			}

			// The shape, and nothing else.
			engine := def.Config.Components[common.ComponentEngine].Defaults
			require.NotNil(t, engine, "engine defaults")
			assert.Equal(t, corev1alpha1.ComponentSpec{Replicas: new(defaultReplicasPerShard)}, *engine, "engine defaults carry the shape only")
			assert.Nil(t, def.Config.Components[common.ComponentMonitoring].Defaults, "monitoring has no defaults")

			// The default preset has the same shape, in memory only.
			preset := presets[name].Spec.Components[common.ComponentEngine]
			require.NotNil(t, preset.Replicas)
			assert.Equal(t, defaultReplicasPerShard, *preset.Replicas)
			assert.Equal(t, &corev1alpha1.Storage{Type: corev1alpha1.StorageTypeEphemeral}, preset.Storage,
				"the default preset keeps the data in memory, which absent storage no longer means")
			require.NotNil(t, preset.Resources, "the default preset sizes the engine")
			if name == common.TopologyCluster {
				assert.Equal(t, int32(defaultClusterShards), resolveShards(presets[name]))
			}

			// The form pre-fills the default preset: limits only.
			form := formDefaults(t, def.UI)
			for path := range form {
				assert.NotContains(t, path, ".resources.requests.", "the form pre-fills limits only")
			}
			assert.Empty(t, preset.Resources.Requests)
			assert.Equal(t, strconv.Itoa(int(*preset.Replicas)), form["spec.components.engine.replicas"])
			assertQuantity(t, preset.Resources.Limits[corev1.ResourceCPU], form, "spec.components.engine.resources.limits.cpu")
			assertQuantity(t, preset.Resources.Limits[corev1.ResourceMemory], form, "spec.components.engine.resources.limits.memory")
			assert.Equal(t, string(preset.Storage.Type), form["spec.components.engine.storage.type"],
				"the form pre-selects the default preset's storage type")
			assert.NotContains(t, form, "spec.components.engine.storage.size", "in memory, so the form pre-fills no disk")
			assert.Equal(t, string(storageReclaimPolicy(&corev1alpha1.Instance{})), form["spec.components.engine.parameters.storageReclaimPolicy"],
				"the form pre-fills what an unset storageReclaimPolicy means")
			assertQuantity(t, exporterResources.Limits[corev1.ResourceCPU], form, "spec.components.monitoring.resources.limits.cpu")
			assertQuantity(t, exporterResources.Limits[corev1.ResourceMemory], form, "spec.components.monitoring.resources.limits.memory")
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

// The topology the Provider declares as the default is the one the provider
// runs for an Instance that names none: core does not write it into the
// Instance (openeverest/openeverest#3996).
func TestDefaultTopologyIsTheGoFallback(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join(topologiesDir, "..", "provider.yaml"))
	require.NoError(t, err)
	var def struct {
		DefaultTopology string `json:"defaultTopology"`
	}
	require.NoError(t, yaml.Unmarshal(data, &def))
	require.Equal(t, common.TopologyReplication, def.DefaultTopology)

	spec := generatedProviderSpec(t)
	assert.Contains(t, spec.Topologies, def.DefaultTopology)
	// provider-sdk writes it into the Provider from openeverest/provider-sdk#95.
	if spec.DefaultTopology != "" {
		assert.Equal(t, def.DefaultTopology, spec.DefaultTopology)
	}

	clusterSpec := func(topology *corev1alpha1.TopologySpec) any {
		in := newTestInstance(`{"tls":{"mode":"disabled"}}`, true)
		in.Spec.Topology = topology
		c, _ := newTestContext(t, in, interceptor.Funcs{})
		got, err := buildClusterSpec(c)
		require.NoError(t, err)
		return got
	}
	assert.Equal(t, clusterSpec(&corev1alpha1.TopologySpec{Type: def.DefaultTopology}), clusterSpec(nil),
		"an Instance without a topology runs as the default topology")
	assert.Equal(t, clusterSpec(&corev1alpha1.TopologySpec{Type: def.DefaultTopology}), clusterSpec(&corev1alpha1.TopologySpec{}),
		"an Instance with an empty topology type runs as the default topology")
}
