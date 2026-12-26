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
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"sigs.k8s.io/yaml"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"

	"github.com/openeverest/provider-valkey/internal/common"
)

const chartDir = "../../charts/provider-valkey"

// renderChart renders the chart's templates with the values of values.yaml
// and the given presets in place of its own, and returns the rendered
// manifests by template path. The valkey-operator subchart is left out: the
// tests read the provider's own templates.
func renderChart(t *testing.T, presets []map[string]any) (map[string]string, error) {
	t.Helper()
	ch, err := loader.Load(chartDir)
	require.NoError(t, err)
	ch.Metadata.Dependencies = nil

	values := map[string]any{}
	if presets != nil {
		values["presets"] = presets
	}
	vals, err := chartutil.ToRenderValues(ch, values,
		chartutil.ReleaseOptions{Name: "provider-valkey", Namespace: "provider-system", IsInstall: true},
		chartutil.DefaultCapabilities)
	require.NoError(t, err)
	return engine.Render(ch, vals)
}

// valuesPresets returns the presets of values.yaml, as values to change.
func valuesPresets(t *testing.T) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(chartValuesPath)
	require.NoError(t, err)
	var values struct {
		Presets []map[string]any `json:"presets"`
	}
	require.NoError(t, yaml.Unmarshal(data, &values))
	require.NotEmpty(t, values.Presets)
	return values.Presets
}

// renderedDefaultPresets returns spec.topologies.<name>.defaultPreset of the
// rendered Provider, by topology, for the topologies that set one, and
// checks that each names a ClusterInstancePreset the chart renders.
func renderedDefaultPresets(t *testing.T, manifests map[string]string) map[string]string {
	t.Helper()
	var provider struct {
		Kind string `json:"kind"`
		Spec struct {
			Topologies map[string]struct {
				DefaultPreset string `json:"defaultPreset"`
			} `json:"topologies"`
		} `json:"spec"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(manifests["provider-valkey/templates/provider.yaml"]), &provider), "the rendered Provider")
	require.Equal(t, "Provider", provider.Kind)

	presets := map[string]bool{}
	for doc := range strings.SplitSeq(manifests["provider-valkey/templates/clusterinstancepresets.yaml"], "\n---") {
		var preset struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		require.NoError(t, yaml.Unmarshal([]byte(doc), &preset))
		if preset.Kind == "ClusterInstancePreset" {
			presets[preset.Metadata.Name] = true
		}
	}

	defaults := map[string]string{}
	for topology, spec := range provider.Spec.Topologies {
		if spec.DefaultPreset == "" {
			continue
		}
		assert.True(t, presets[spec.DefaultPreset], "topology %s names %s as its default preset, which the chart does not render", topology, spec.DefaultPreset)
		defaults[topology] = spec.DefaultPreset
	}
	return defaults
}

// setDefault marks the named preset of presets as the default, or not.
func setDefault(t *testing.T, presets []map[string]any, name string, isDefault bool) {
	t.Helper()
	for _, p := range presets {
		if p["name"] == name {
			p["default"] = isDefault
			return
		}
	}
	t.Fatalf("no preset %s in values.yaml", name)
}

// The Provider names the default preset of each topology, from the presets
// marked default: true in values, as the name of the ClusterInstancePreset
// the chart renders for it (spec 015 D-8, openeverest/openeverest#4094).
func TestChartProviderNamesDefaultPresets(t *testing.T) {
	t.Parallel()

	t.Run("values.yaml", func(t *testing.T) {
		t.Parallel()
		manifests, err := renderChart(t, nil)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{
			common.TopologyReplication: "valkey-dev",
			common.TopologyCluster:     "valkey-dev-cluster",
		}, renderedDefaultPresets(t, manifests))
	})

	t.Run("the rest of the spec is the generated one", func(t *testing.T) {
		t.Parallel()
		manifests, err := renderChart(t, nil)
		require.NoError(t, err)
		var rendered struct {
			Spec map[string]any `json:"spec"`
		}
		require.NoError(t, yaml.Unmarshal([]byte(manifests["provider-valkey/templates/provider.yaml"]), &rendered))
		for _, topology := range rendered.Spec["topologies"].(map[string]any) {
			delete(topology.(map[string]any), "defaultPreset")
		}
		data, err := os.ReadFile(providerSpecPath)
		require.NoError(t, err)
		var generated struct {
			Spec map[string]any `json:"spec"`
		}
		require.NoError(t, yaml.Unmarshal(data, &generated))
		assert.Equal(t, generated.Spec, rendered.Spec)
	})

	t.Run("moving default: true moves the default preset", func(t *testing.T) {
		t.Parallel()
		presets := valuesPresets(t)
		setDefault(t, presets, "dev", false)
		setDefault(t, presets, "persistent", true)
		manifests, err := renderChart(t, presets)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{
			common.TopologyReplication: "valkey-persistent",
			common.TopologyCluster:     "valkey-dev-cluster",
		}, renderedDefaultPresets(t, manifests))
	})

	t.Run("a topology without a default preset names none", func(t *testing.T) {
		t.Parallel()
		presets := valuesPresets(t)
		setDefault(t, presets, "dev-cluster", false)
		manifests, err := renderChart(t, presets)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{common.TopologyReplication: "valkey-dev"}, renderedDefaultPresets(t, manifests))
	})

	t.Run("a disabled preset is not the default", func(t *testing.T) {
		t.Parallel()
		presets := valuesPresets(t)
		for _, p := range presets {
			if p["name"] == "dev" {
				p["enabled"] = false
			}
		}
		manifests, err := renderChart(t, presets)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{common.TopologyCluster: "valkey-dev-cluster"}, renderedDefaultPresets(t, manifests))
	})

	failures := []struct {
		name    string
		change  func(t *testing.T, presets []map[string]any) []map[string]any
		message string
	}{
		{
			name: "two default presets for one topology",
			change: func(t *testing.T, presets []map[string]any) []map[string]any {
				setDefault(t, presets, "persistent", true)
				return presets
			},
			message: `presets dev and persistent are both the default for topology "replication"`,
		},
		{
			name: "a default preset without a topology",
			change: func(_ *testing.T, presets []map[string]any) []map[string]any {
				return append(presets, map[string]any{"name": "bare", "enabled": true, "default": true, "spec": map[string]any{}})
			},
			message: "preset bare is a default preset but sets no spec.topology.type",
		},
		{
			name: "a default preset of a topology the provider does not have",
			change: func(_ *testing.T, presets []map[string]any) []map[string]any {
				return append(presets, map[string]any{"name": "sentinel", "enabled": true, "default": true,
					"spec": map[string]any{"topology": map[string]any{"type": "sentinel"}}})
			},
			message: `preset valkey-sentinel is the default for topology "sentinel", which the provider does not have`,
		},
	}
	for _, tt := range failures {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := renderChart(t, tt.change(t, valuesPresets(t)))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.message)
		})
	}
}

// The presets the chart renders choose their storage.type: the dev presets
// keep the data in memory with storage.type Ephemeral, which absent storage
// no longer means (spec 015 D-10), and the others keep it on volumes.
func TestChartPresetsWriteStorageType(t *testing.T) {
	t.Parallel()
	manifests, err := renderChart(t, nil)
	require.NoError(t, err)

	storages := map[string]*corev1alpha1.Storage{}
	for doc := range strings.SplitSeq(manifests["provider-valkey/templates/clusterinstancepresets.yaml"], "\n---") {
		var preset struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec corev1alpha1.ClusterInstancePresetSpec `json:"spec"`
		}
		require.NoError(t, yaml.Unmarshal([]byte(doc), &preset))
		if preset.Kind == "ClusterInstancePreset" {
			storages[preset.Metadata.Name] = preset.Spec.Components[common.ComponentEngine].Storage
		}
	}

	ephemeral := &corev1alpha1.Storage{Type: corev1alpha1.StorageTypeEphemeral}
	assert.Equal(t, ephemeral, storages["valkey-dev"], "valkey-dev")
	assert.Equal(t, ephemeral, storages["valkey-dev-cluster"], "valkey-dev-cluster")
	for name, size := range map[string]string{
		"valkey-persistent":       "10Gi",
		"valkey-prod-replication": "25Gi",
		"valkey-prod-cluster":     "25Gi",
	} {
		storage := storages[name]
		if assert.NotNil(t, storage, name) {
			assert.False(t, storage.IsEphemeral(), name)
			assert.Equal(t, size, storage.Size.String(), name)
		}
	}
	assert.Len(t, storages, 5)
}
