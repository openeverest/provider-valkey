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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller/validationtest"

	"github.com/openeverest/provider-valkey/internal/common"
)

const chartValuesPath = "../../charts/provider-valkey/values.yaml"

// chartPresets returns the ClusterInstancePresets the chart installs by
// default, keyed by name, as Instances built from their spec.
func chartPresets(t *testing.T) map[string]*corev1alpha1.Instance {
	t.Helper()
	data, err := os.ReadFile(chartValuesPath)
	require.NoError(t, err)
	var values struct {
		Provider struct {
			Name      string `json:"name"`
			ShortName string `json:"shortName"`
		} `json:"provider"`
		Presets []struct {
			Name    string            `json:"name"`
			Enabled bool              `json:"enabled"`
			Labels  map[string]string `json:"labels"`
			Spec    json.RawMessage   `json:"spec"`
		} `json:"presets"`
	}
	require.NoError(t, yaml.Unmarshal(data, &values))
	require.Equal(t, common.ProviderName, values.Provider.Name)
	require.NotEmpty(t, values.Provider.ShortName)

	presets := map[string]*corev1alpha1.Instance{}
	for _, p := range values.Presets {
		require.NotEmpty(t, p.Name)
		if !p.Enabled {
			continue
		}
		var spec corev1alpha1.ClusterInstancePresetSpec
		// Strict, like the API server: a field the Instance does not have
		// would be pruned from the preset without notice.
		require.NoError(t, yaml.UnmarshalStrict(p.Spec, &spec), "preset %s", p.Name)
		assert.Empty(t, spec.ProviderRef.Name, "preset %s: the chart sets providerRef", p.Name)
		spec.ProviderRef.Name = values.Provider.Name

		name := values.Provider.ShortName + "-" + p.Name
		presets[name] = &corev1alpha1.Instance{
			// The Instance carries the preset's labels, so that tests can
			// find the default preset.
			ObjectMeta: metav1.ObjectMeta{Name: "from-" + name, Namespace: "default", Labels: p.Labels},
			Spec:       spec.InstanceSpec,
		}
	}
	return presets
}

// defaultPresetLabel marks the ClusterInstancePreset the CLI and the UI pick
// for its provider and topology.
const defaultPresetLabel = "openeverest.io/default-preset"

// defaultPresets returns the default preset of each topology, as an Instance,
// and fails unless every topology has exactly one.
func defaultPresets(t *testing.T) map[string]*corev1alpha1.Instance {
	t.Helper()
	defaults := map[string]*corev1alpha1.Instance{}
	for name, in := range chartPresets(t) {
		if in.Labels[defaultPresetLabel] != "true" {
			continue
		}
		require.NotNil(t, in.Spec.Topology, "preset %s names its topology", name)
		topology := in.Spec.Topology.Type
		require.NotEmpty(t, topology, "preset %s names its topology", name)
		require.NotContains(t, defaults, topology, "two default presets for the %s topology", topology)
		defaults[topology] = in
	}
	for topology := range generatedProviderSpec(t).Topologies {
		require.Contains(t, defaults, topology, "no default preset for the %s topology", topology)
	}
	return defaults
}

// generatedProviderSpec reads the Provider spec the chart installs.
func generatedProviderSpec(t *testing.T) corev1alpha1.ProviderSpec {
	t.Helper()
	data, err := os.ReadFile(providerSpecPath)
	require.NoError(t, err)
	var provider struct {
		Spec corev1alpha1.ProviderSpec `json:"spec"`
	}
	require.NoError(t, yaml.Unmarshal(data, &provider))
	return provider.Spec
}

// Every preset the chart ships must create a valid Instance on the
// provider's default version, and every topology must have one.
func TestChartPresetsAreValidInstances(t *testing.T) {
	t.Parallel()
	v := validationtest.New(t, New(Options{}), providerSpecPath)
	presets := chartPresets(t)
	require.NotEmpty(t, presets)
	spec := generatedProviderSpec(t)

	topologies := map[string]bool{}
	for name, in := range presets {
		t.Run(name, func(t *testing.T) {
			res := v.Run(in.DeepCopy(), nil)
			assert.Empty(t, res.Errors, "preset %s", name)
		})
		assert.Equal(t, spec.DefaultVersion, in.Spec.Version, "preset %s pins the default version bundle", name)
		require.NotNil(t, in.Spec.Topology, "preset %s names its topology", name)
		topologies[in.Spec.Topology.Type] = true
	}
	for topology := range spec.Topologies {
		assert.True(t, topologies[topology], "no preset for the %s topology", topology)
	}
}
