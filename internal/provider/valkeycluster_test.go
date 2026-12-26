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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	valkeyv1alpha1 "github.com/valkey-io/valkey-operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"

	"github.com/openeverest/provider-valkey/internal/common"
)

func TestBuildClusterSpecReplicasPerShard(t *testing.T) {
	tests := []struct {
		name     string
		replicas *int32
		want     int32
	}{
		{name: "unset", want: 1},
		{name: "none", replicas: new(int32(0)), want: 0},
		{name: "two", replicas: new(int32(2)), want: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := newTestInstance("", false)
			engine := in.Spec.Components[common.ComponentEngine]
			engine.Replicas = tt.replicas
			in.Spec.Components[common.ComponentEngine] = engine
			c, _ := newTestContext(t, in, interceptor.Funcs{})

			spec, err := buildClusterSpec(c)
			require.NoError(t, err)
			assert.Equal(t, tt.want, spec.ReplicasPerShard)
			assertDeprecatedFieldUnset(t, spec, "replicas")
		})
	}
}

func TestBuildClusterSpecShards(t *testing.T) {
	tests := []struct {
		name     string
		topology string
		params   string
		want     int32
	}{
		{name: "replication", topology: common.TopologyReplication, want: 1},
		{name: "topology unset", want: 1},
		{name: "cluster, shards unset", topology: common.TopologyCluster, want: 3},
		{name: "cluster with five shards", topology: common.TopologyCluster, params: `{"numShards":5}`, want: 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := newTestInstance("", false)
			in.Spec.Topology = nil
			if tt.topology != "" {
				in.Spec.Topology = &corev1alpha1.TopologySpec{Type: tt.topology}
			}
			if tt.params != "" {
				in.Spec.Topology.Parameters = &runtime.RawExtension{Raw: []byte(tt.params)}
			}
			c, _ := newTestContext(t, in, interceptor.Funcs{})

			spec, err := buildClusterSpec(c)
			require.NoError(t, err)
			assert.Equal(t, tt.want, spec.Shards)
		})
	}
}

// Engine resources have no default: without them, or with resources: {},
// the Valkey server has no requests and no limits.
func TestBuildClusterSpecEngineResources(t *testing.T) {
	custom := corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("4Gi")}}
	tests := []struct {
		name      string
		resources *corev1.ResourceRequirements
		want      corev1.ResourceRequirements
	}{
		{name: "unset", want: corev1.ResourceRequirements{}},
		{name: "empty", resources: &corev1.ResourceRequirements{}, want: corev1.ResourceRequirements{}},
		{name: "set", resources: &custom, want: custom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := newTestInstance("", false)
			engine := in.Spec.Components[common.ComponentEngine]
			engine.Resources = tt.resources
			in.Spec.Components[common.ComponentEngine] = engine
			c, _ := newTestContext(t, in, interceptor.Funcs{})

			spec, err := buildClusterSpec(c)
			require.NoError(t, err)
			assert.True(t, equality.Semantic.DeepEqual(tt.want, spec.Resources), "resources = %+v, want %+v", spec.Resources, tt.want)
		})
	}
}

// An engine with storage.type Persistent gets volumes of storage.size,
// deleted with the Instance; with Ephemeral, the cluster runs in memory, as
// does an Instance stored without storage or with a Persistent one without
// a size (2.0.0-alpha.2's storage: {}). valkey-operator can neither add
// persistence to an existing cluster nor remove it.
func TestBuildClusterSpecEnginePersistence(t *testing.T) {
	fast := "fast"
	// volume is what Sync applies: the size and class asked for, and the
	// volumes deleted with the Instance unless it asks to retain them.
	volume := func(size string, class *string) *valkeyv1alpha1.PersistenceSpec {
		return &valkeyv1alpha1.PersistenceSpec{
			Size:             resource.MustParse(size),
			StorageClassName: class,
			ReclaimPolicy:    valkeyv1alpha1.PersistenceReclaimPolicyDelete,
		}
	}
	kept := func(p *valkeyv1alpha1.PersistenceSpec) *valkeyv1alpha1.PersistenceSpec {
		p.ReclaimPolicy = valkeyv1alpha1.PersistenceReclaimPolicyRetain
		return p
	}
	const retainParameters = `{"storageReclaimPolicy":"Retain"}`
	ephemeral := healthyCluster(1, func(vc *valkeyv1alpha1.ValkeyCluster) { vc.Spec.Persistence = nil })
	retained := healthyCluster(1, func(vc *valkeyv1alpha1.ValkeyCluster) {
		vc.Spec.Persistence = &valkeyv1alpha1.PersistenceSpec{
			Size:             resource.MustParse("20Gi"),
			StorageClassName: &fast,
			ReclaimPolicy:    valkeyv1alpha1.PersistenceReclaimPolicyRetain,
		}
	})
	tests := []struct {
		name       string
		storage    *corev1alpha1.Storage
		parameters string
		live       *valkeyv1alpha1.ValkeyCluster
		want       *valkeyv1alpha1.PersistenceSpec
	}{
		{name: "Ephemeral", storage: &corev1alpha1.Storage{Type: corev1alpha1.StorageTypeEphemeral}},
		// The CRD refuses a size with Ephemeral; Sync keeps it in memory.
		{name: "Ephemeral with a size", storage: &corev1alpha1.Storage{Type: corev1alpha1.StorageTypeEphemeral, Size: resource.MustParse("20Gi")}},
		{
			name:    "Persistent with a size",
			storage: &corev1alpha1.Storage{Type: corev1alpha1.StorageTypePersistent, Size: resource.MustParse("20Gi"), StorageClass: &fast},
			want:    volume("20Gi", &fast),
		},
		// A stored Instance from before storage.type.
		{name: "unset"},
		// No volumes, so nothing to retain: still no persistence.
		{name: "unset, asking to retain", parameters: retainParameters},
		{name: "Ephemeral, asking to retain", storage: &corev1alpha1.Storage{Type: corev1alpha1.StorageTypeEphemeral}, parameters: retainParameters},
		{name: "storage class only, asking to retain", storage: &corev1alpha1.Storage{StorageClass: &fast}, parameters: retainParameters},
		{name: "size set, asking to retain", storage: &corev1alpha1.Storage{Size: resource.MustParse("20Gi"), StorageClass: &fast}, parameters: retainParameters, want: kept(volume("20Gi", &fast))},
		{name: "empty", storage: &corev1alpha1.Storage{}},
		{name: "Persistent without a size", storage: &corev1alpha1.Storage{Type: corev1alpha1.StorageTypePersistent}},
		{name: "storage class only", storage: &corev1alpha1.Storage{StorageClass: &fast}},
		{name: "size set", storage: &corev1alpha1.Storage{Size: resource.MustParse("20Gi"), StorageClass: &fast}, want: volume("20Gi", &fast)},
		{name: "unset on a cluster without a volume", live: ephemeral},
		{name: "Ephemeral on a cluster without a volume", storage: &corev1alpha1.Storage{Type: corev1alpha1.StorageTypeEphemeral}, live: ephemeral},
		// ValidateReferences rejects it; the operator would too.
		{
			name:    "size set on a cluster without a volume",
			storage: &corev1alpha1.Storage{Size: resource.MustParse("10Gi")},
			live:    ephemeral,
			want:    volume("10Gi", nil),
		},
		// Clusters of earlier releases kept their volumes on deletion.
		{name: "size set on a cluster that retains its volumes", storage: &corev1alpha1.Storage{Size: resource.MustParse("20Gi"), StorageClass: &fast}, live: retained, want: volume("20Gi", &fast)},
		// ValidateReferences rejects removing the size; the cluster keeps its
		// volumes rather than fail every Sync.
		{name: "unset on a cluster with a volume", live: retained, want: volume("20Gi", &fast)},
		{name: "Ephemeral on a cluster with a volume", storage: &corev1alpha1.Storage{Type: corev1alpha1.StorageTypeEphemeral}, live: retained, want: volume("20Gi", &fast)},
		{name: "unset on a cluster with a volume, asking to retain", live: retained, parameters: retainParameters, want: kept(volume("20Gi", &fast))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := newTestInstance("", false)
			engine := in.Spec.Components[common.ComponentEngine]
			engine.Storage = tt.storage
			in.Spec.Components[common.ComponentEngine] = engine
			if tt.parameters != "" {
				engineParameters(tt.parameters)(in)
			}
			var objs []client.Object
			if tt.live != nil {
				objs = append(objs, tt.live)
			}
			c, _ := newTestContext(t, in, interceptor.Funcs{}, objs...)

			spec, err := buildClusterSpec(c)
			require.NoError(t, err)
			assert.True(t, equality.Semantic.DeepEqual(tt.want, spec.Persistence), "persistence = %+v, want %+v", spec.Persistence, tt.want)
		})
	}
}

// The exporter sidecar of the monitoring component gets the default
// resources unless the component sets them; resources: {} is a value, no
// requests and no limits.
func TestBuildClusterSpecExporterResources(t *testing.T) {
	custom := corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m")}}
	tests := []struct {
		name      string
		resources *corev1.ResourceRequirements
		want      corev1.ResourceRequirements
	}{
		{name: "unset", want: exporterResources},
		{name: "empty", resources: &corev1.ResourceRequirements{}, want: corev1.ResourceRequirements{}},
		{name: "set", resources: &custom, want: custom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := newTestInstance("", true)
			monitoring := in.Spec.Components[common.ComponentMonitoring]
			monitoring.Resources = tt.resources
			in.Spec.Components[common.ComponentMonitoring] = monitoring
			c, _ := newTestContext(t, in, interceptor.Funcs{})

			spec, err := buildClusterSpec(c)
			require.NoError(t, err)
			assert.True(t, equality.Semantic.DeepEqual(tt.want, spec.Exporter.Resources), "resources = %+v, want %+v", spec.Exporter.Resources, tt.want)
		})
	}
}

// The dataset is capped at 75% of the server's memory limit, rounded down to
// bytes, unless the user sets maxmemory; without a memory limit it is not
// capped. maxmemory-policy keeps Valkey's default.
func TestBuildClusterSpecMaxMemory(t *testing.T) {
	limits := func(memory string) *corev1.ResourceRequirements {
		return &corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(memory)}}
	}
	tests := []struct {
		name      string
		resources *corev1.ResourceRequirements
		config    string
		want      string // "" for no maxmemory
	}{
		{name: "no resources"},
		{name: "limit set", resources: limits("2Gi"), want: "1610612736"},
		{name: "limit not divisible by four", resources: limits("1001"), want: "750"},
		{name: "user maxmemory wins", resources: limits("1Gi"), config: `{"config":{"maxmemory":"100mb"}}`, want: "100mb"},
		{
			name: "other user config is kept", resources: limits("1Gi"),
			config: `{"config":{"maxmemory-policy":"allkeys-lru"}}`, want: "805306368",
		},
		{name: "empty resources", resources: &corev1.ResourceRequirements{}},
		{
			name: "requests only",
			resources: &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")}},
		},
		{
			name:      "CPU limit only",
			resources: &corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := newTestInstance(`{"tls":{"mode":"disabled"}}`, false)
			engine := in.Spec.Components[common.ComponentEngine]
			engine.Resources = tt.resources
			if tt.config != "" {
				engine.Parameters = &runtime.RawExtension{Raw: []byte(tt.config)}
			}
			in.Spec.Components[common.ComponentEngine] = engine
			c, _ := newTestContext(t, in, interceptor.Funcs{})

			spec, err := buildClusterSpec(c)
			require.NoError(t, err)
			got, set := spec.Config["maxmemory"]
			if tt.want == "" {
				assert.False(t, set, "maxmemory = %q, want unset", got)
			} else {
				assert.Equal(t, tt.want, got)
			}
			if tt.config == "" {
				assert.NotContains(t, spec.Config, "maxmemory-policy", "the policy keeps Valkey's default")
			}
		})
	}
}

func TestBuildClusterSpecDefaultUser(t *testing.T) {
	c, _ := newTestContext(t, newTestInstance("", false), interceptor.Funcs{})

	spec, err := buildClusterSpec(c)
	require.NoError(t, err)
	assertDeprecatedFieldUnset(t, spec, "users")
	want := &valkeyv1alpha1.ACLSpec{Users: []valkeyv1alpha1.ACLUserSpec{{
		Name:  "default",
		State: valkeyv1alpha1.ACLUserStateEnabled,
		Password: &valkeyv1alpha1.ACLUserPassword{
			Type:   valkeyv1alpha1.ACLPasswordTypeSecret,
			Secret: &valkeyv1alpha1.PasswordSecretSpec{Name: testInstance + "-auth", Keys: []string{"default"}},
		},
		ACLPermissions: valkeyv1alpha1.ACLPermissions{RawAcl: "+@all ~* &*"},
	}}}
	if !equality.Semantic.DeepEqual(spec.ACL, want) {
		t.Errorf("acl = %+v, want %+v", spec.ACL, want)
	}
}

// assertDeprecatedFieldUnset checks that the serialized spec leaves out a
// deprecated field: valkey-operator rejects a spec that sets it alongside its
// replacement.
func assertDeprecatedFieldUnset(t *testing.T, spec valkeyv1alpha1.ValkeyClusterSpec, field string) {
	t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal spec: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("unmarshal spec: %v", err)
	}
	if value, ok := fields[field]; ok {
		t.Errorf("deprecated %s = %s, want unset", field, value)
	}
}
