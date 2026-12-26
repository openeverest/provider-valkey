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
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	valkeyv1alpha1 "github.com/valkey-io/valkey-operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller/validationtest"

	"github.com/openeverest/provider-valkey/internal/common"
)

const (
	providerSpecPath   = "../../charts/provider-valkey/generated/provider-spec.yaml"
	replicationFixture = "testdata/validate/replication.yaml"
	clusterFixture     = "testdata/validate/cluster.yaml"
)

// component applies mutate to the named component of the Instance.
func component(name string, mutate func(*corev1alpha1.ComponentSpec)) func(*corev1alpha1.Instance) {
	return func(in *corev1alpha1.Instance) {
		c := in.Spec.Components[name]
		mutate(&c)
		in.Spec.Components[name] = c
	}
}

// engineParameters sets the engine's raw parameters.
func engineParameters(raw string) func(*corev1alpha1.Instance) {
	return component(common.ComponentEngine, func(c *corev1alpha1.ComponentSpec) {
		c.Parameters = &runtime.RawExtension{Raw: []byte(raw)}
	})
}

// instanceParameters sets the raw spec.parameters.
func instanceParameters(raw string) func(*corev1alpha1.Instance) {
	return func(in *corev1alpha1.Instance) {
		in.Spec.Parameters = &runtime.RawExtension{Raw: []byte(raw)}
	}
}

// monitoringParameters adds the monitoring component with the raw parameters.
func monitoringParameters(raw string) func(*corev1alpha1.Instance) {
	return func(in *corev1alpha1.Instance) {
		in.Spec.Components[common.ComponentMonitoring] = corev1alpha1.ComponentSpec{
			Parameters: &runtime.RawExtension{Raw: []byte(raw)},
		}
	}
}

// engineResources sets the engine's resources.
func engineResources(resources *corev1.ResourceRequirements) func(*corev1alpha1.Instance) {
	return component(common.ComponentEngine, func(c *corev1alpha1.ComponentSpec) { c.Resources = resources })
}

// withExporterResources adds the monitoring component with the resources.
func withExporterResources(resources *corev1.ResourceRequirements) func(*corev1alpha1.Instance) {
	return func(in *corev1alpha1.Instance) {
		in.Spec.Components[common.ComponentMonitoring] = corev1alpha1.ComponentSpec{
			Type:      common.ComponentTypeExporter,
			Resources: resources,
		}
	}
}

// withStorage sets the engine's storage; nil removes it.
func withStorage(storage *corev1alpha1.Storage) func(*corev1alpha1.Instance) {
	return component(common.ComponentEngine, func(c *corev1alpha1.ComponentSpec) { c.Storage = storage })
}

// ephemeralStorage keeps the data in memory only.
func ephemeralStorage() *corev1alpha1.Storage {
	return &corev1alpha1.Storage{Type: corev1alpha1.StorageTypeEphemeral}
}

// persistentStorage keeps the data on volumes of size.
func persistentStorage(size string) *corev1alpha1.Storage {
	return &corev1alpha1.Storage{Type: corev1alpha1.StorageTypePersistent, Size: resource.MustParse(size)}
}

// resourceList returns a list of one quantity.
func resourceList(name corev1.ResourceName, quantity string) corev1.ResourceList {
	return corev1.ResourceList{name: resource.MustParse(quantity)}
}

// Persistence stays as the instance was created, read from the live
// cluster: valkey-operator can neither add a volume to an existing cluster
// nor remove one. Ephemeral, no storage and a Persistent storage without a
// size are in memory.
func TestValidateStorageReferences(t *testing.T) {
	ephemeral := healthyCluster(1, func(vc *valkeyv1alpha1.ValkeyCluster) { vc.Spec.Persistence = nil })
	inMemory := &corev1alpha1.Storage{Type: corev1alpha1.StorageTypeEphemeral}
	sized := &corev1alpha1.Storage{Type: corev1alpha1.StorageTypePersistent, Size: resource.MustParse("10Gi")}
	const typePath = "spec.components[engine].storage.type"
	tests := []struct {
		name    string
		storage *corev1alpha1.Storage
		live    *valkeyv1alpha1.ValkeyCluster
		want    []string
	}{
		{name: "Persistent on a new instance", storage: sized},
		{name: "Ephemeral on a new instance", storage: inMemory},
		{name: "no storage on a new instance"},
		{name: "size on a cluster with a volume", storage: &corev1alpha1.Storage{Size: resource.MustParse("20Gi")}, live: healthyCluster(1)},
		{name: "Ephemeral on a cluster without a volume", storage: inMemory, live: ephemeral},
		{name: "no storage on a cluster without a volume", live: ephemeral},
		{name: "empty storage on a cluster without a volume", storage: &corev1alpha1.Storage{}, live: ephemeral},
		{name: "Persistent on a cluster without a volume", storage: sized, live: ephemeral, want: []string{typePath}},
		{name: "Ephemeral on a cluster with a volume", storage: inMemory, live: healthyCluster(1), want: []string{typePath}},
		{
			name:    "Ephemeral with a size on a cluster with a volume",
			storage: &corev1alpha1.Storage{Type: corev1alpha1.StorageTypeEphemeral, Size: resource.MustParse("10Gi")},
			live:    healthyCluster(1),
			want:    []string{typePath},
		},
		{name: "no storage on a cluster with a volume", live: healthyCluster(1), want: []string{typePath}},
		{name: "empty storage on a cluster with a volume", storage: &corev1alpha1.Storage{}, live: healthyCluster(1), want: []string{typePath}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := newTestInstance(`{"tls":{"mode":"disabled"}}`, false)
			engine := in.Spec.Components[common.ComponentEngine]
			engine.Storage = tt.storage
			in.Spec.Components[common.ComponentEngine] = engine
			var objs []client.Object
			if tt.live != nil {
				objs = append(objs, tt.live.DeepCopy())
			}
			c, _ := newTestContext(t, in, interceptor.Funcs{}, objs...)

			errs, err := validateStorageReferences(c)
			require.NoError(t, err)
			var got []string
			for _, e := range errs {
				got = append(got, e.Field)
				assert.Contains(t, e.Detail, "keep storage.type", "the message says which storage.type to keep")
			}
			assert.Equal(t, tt.want, got, "errors: %v", errs)
		})
	}
}

func TestValidateEngineConfigLimit(t *testing.T) {
	config := make(map[string]string, 1001)
	for i := 0; i < 1000; i++ {
		config[fmt.Sprintf("key-%d", i)] = "value"
	}
	instance := &corev1alpha1.Instance{}
	instance.Spec.Components = map[string]corev1alpha1.ComponentSpec{common.ComponentEngine: {}}
	setConfig := func() {
		raw, err := json.Marshal(map[string]any{"config": config})
		if err != nil {
			t.Fatal(err)
		}
		engineParameters(string(raw))(instance)
	}
	setConfig()
	assert.Empty(t, validateEngineConfig(instance))

	config["one-more"] = "value"
	setConfig()
	errs := validateEngineConfig(instance)
	if assert.Len(t, errs, 1) {
		assert.Equal(t, "spec.components[engine].parameters.config", errs[0].Field)
	}
}

// TestValidate runs the checks the runtime runs before every Sync: the
// schemas, supportedFields and catalog the provider publishes, then Validate.
func TestValidate(t *testing.T) {
	t.Parallel()
	v := validationtest.New(t, New(Options{}), providerSpecPath)

	tests := []struct {
		name    string
		fixture string
		mutate  func(*corev1alpha1.Instance)
		// old turns the fixture into the stored Instance of an update; nil validates a create.
		old  func(*corev1alpha1.Instance)
		want []string
		// warns is whether Validate returns warnings.
		warns bool
	}{
		{name: "valid replication", fixture: replicationFixture},
		{name: "valid cluster", fixture: clusterFixture},
		{
			name: "valid engine config", fixture: replicationFixture,
			mutate: engineParameters(`{"config":{"maxmemory-policy":"noeviction"}}`),
		},
		{
			name: "storage reclaim policy delete", fixture: replicationFixture,
			mutate: engineParameters(`{"storageReclaimPolicy":"Delete"}`),
		},
		{
			name: "Retain with Ephemeral warns", fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				engineParameters(`{"storageReclaimPolicy":"Retain"}`)(in)
				withStorage(ephemeralStorage())(in)
			},
			warns: true,
		},
		{
			name: "Retain with storage", fixture: replicationFixture,
			mutate: engineParameters(`{"storageReclaimPolicy":"Retain"}`),
		},
		{
			name: "Delete with Ephemeral", fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				engineParameters(`{"storageReclaimPolicy":"Delete"}`)(in)
				withStorage(ephemeralStorage())(in)
			},
		},
		{
			name: "reconciling a stored Instance without storage, asking to retain, warns", fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				engineParameters(`{"storageReclaimPolicy":"Retain"}`)(in)
				withStorage(nil)(in)
				in.ResourceVersion = "1"
			},
			warns: true,
		},
		{
			name: "unknown storage reclaim policy", fixture: replicationFixture,
			mutate: engineParameters(`{"storageReclaimPolicy":"Recycle"}`),
			want:   []string{"spec.components[engine].parameters.storageReclaimPolicy"},
		},
		{
			name: "uppercase engine config", fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				engineParameters(`{"config":{"MaxMemory":"1gb"}}`)(in)
				in.CreationTimestamp = metav1.Now()
			},
			want: []string{"spec.components[engine].parameters.config[MaxMemory]"},
		},
		{
			name: "reserved engine config", fixture: replicationFixture,
			mutate: engineParameters(`{"config":{"port":"6379"}}`),
			want:   []string{"spec.components[engine].parameters.config[port]"},
		},
		{
			name: "unchanged legacy config warns", fixture: replicationFixture,
			mutate: engineParameters(`{"config":{"MaxMemory":"1gb"}}`),
			old:    engineParameters(`{"config":{"MaxMemory":"1gb"}}`),
			warns:  true,
		},
		{
			name: "reconciling stored legacy config warns", fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				engineParameters(`{"config":{"MaxMemory":"1gb"}}`)(in)
				in.CreationTimestamp = metav1.Now()
				in.ResourceVersion = "1"
			},
			warns: true,
		},
		{
			name: "editing legacy config must fix it", fixture: replicationFixture,
			mutate: engineParameters(`{"config":{"MaxMemory":"2gb"}}`),
			old:    engineParameters(`{"config":{"MaxMemory":"1gb"}}`),
			want:   []string{"spec.components[engine].parameters.config[MaxMemory]"},
		},
		{
			name:    "no topology type",
			fixture: replicationFixture,
			mutate:  func(in *corev1alpha1.Instance) { in.Spec.Topology = nil },
		},
		{
			name:    "unknown version",
			fixture: replicationFixture,
			mutate:  func(in *corev1alpha1.Instance) { in.Spec.Version = "7.2" },
			want:    []string{"spec.version"},
		},
		{
			name:    "engine type other than valkey",
			fixture: replicationFixture,
			mutate:  component(common.ComponentEngine, func(c *corev1alpha1.ComponentSpec) { c.Type = "redis" }),
			want:    []string{"spec.components[engine].type"},
		},
		{
			name:    "fewer than three shards",
			fixture: clusterFixture,
			mutate: func(in *corev1alpha1.Instance) {
				in.Spec.Topology.Parameters = &runtime.RawExtension{Raw: []byte(`{"numShards":2}`)}
			},
			want: []string{"spec.topology.parameters.numShards"},
		},
		{
			name:    "unknown client authentication mode",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"clientAuth":"sometimes"}}`),
			want:    []string{"spec.parameters.tls.clientAuth"},
		},
		{
			name:    "missing engine",
			fixture: clusterFixture,
			mutate:  func(in *corev1alpha1.Instance) { delete(in.Spec.Components, common.ComponentEngine) },
			want:    []string{"spec.components[engine]"},
		},
		{
			name:    "missing engine without a topology type",
			fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				in.Spec.Topology = nil
				delete(in.Spec.Components, common.ComponentEngine)
			},
			want: []string{"spec.components[engine]"},
		},
		{
			name:    "negative engine replicas without a topology type",
			fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				in.Spec.Topology = nil
				component(common.ComponentEngine, func(c *corev1alpha1.ComponentSpec) { c.Replicas = new(int32(-1)) })(in)
			},
			want: []string{"spec.components[engine].replicas"},
		},
		{
			name:    "optional client auth is accepted without TLS",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"mode":"disabled","clientAuth":"optional"}}`),
		},
		{
			name:    "required client auth needs TLS",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"mode":"disabled","clientAuth":"required"}}`),
			want:    []string{"spec.parameters.tls.clientAuth"},
		},
		{
			name:    "certificate user needs TLS",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"mode":"disabled","certificateUser":"cn"}}`),
			want:    []string{"spec.parameters.tls.certificateUser"},
		},
		{
			name:    "certificate user is pointless with client auth disabled",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"clientAuth":"disabled","certificateUser":"cn"}}`),
			want:    []string{"spec.parameters.tls.certificateUser"},
		},
		{
			name:    "certificate user on the default 9.0 bundle",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"clientAuth":"required","certificateUser":"cn"}}`),
		},
		{
			name:    "certificate user needs Valkey 9.0",
			fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				in.Spec.Version = "8.1"
				instanceParameters(`{"tls":{"certificateUser":"cn"}}`)(in)
			},
			want: []string{"spec.parameters.tls.certificateUser"},
		},
		{
			name:    "certificate user on a custom image is left to the operator",
			fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				// The topologies' supportedFields do not offer image.
				in.Spec.Topology = nil
				in.Spec.Version = "8.1"
				instanceParameters(`{"tls":{"certificateUser":"cn"}}`)(in)
				component(common.ComponentEngine, func(c *corev1alpha1.ComponentSpec) {
					c.Image = "registry.example/valkey:custom"
				})(in)
			},
		},
		{
			name:    "running instance keeps requiring client certificates",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"clientAuth":"required","certificateUser":"cn"}}`),
			old: func(in *corev1alpha1.Instance) {
				instanceParameters(`{"tls":{"clientAuth":"required"}}`)(in)
				in.Status.ObservedGeneration = 1
				in.Status.Phase = corev1alpha1.InstancePhaseProvisioned
			},
		},
		{
			name:    "running instance cannot stop requiring client certificates",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"clientAuth":"optional"}}`),
			old: func(in *corev1alpha1.Instance) {
				instanceParameters(`{"tls":{"clientAuth":"required"}}`)(in)
				in.Status.ObservedGeneration = 1
				in.Status.Phase = corev1alpha1.InstancePhaseProvisioned
			},
			want: []string{"spec.parameters.tls.clientAuth"},
		},
		{
			// The provider has created the cluster, whose nodes require client
			// certificates, although it has not been available yet.
			name:    "created instance that has never been available cannot stop requiring client certificates",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"clientAuth":"optional"}}`),
			old: func(in *corev1alpha1.Instance) {
				instanceParameters(`{"tls":{"clientAuth":"required"}}`)(in)
				in.Status.ObservedGeneration = 1
				in.Status.Phase = corev1alpha1.InstancePhasePending
			},
			want: []string{"spec.parameters.tls.clientAuth"},
		},
		{
			name:    "instance no provider has reconciled can stop requiring client certificates",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"clientAuth":"optional"}}`),
			old: func(in *corev1alpha1.Instance) {
				instanceParameters(`{"tls":{"clientAuth":"required"}}`)(in)
				in.Status.ObservedGeneration = -1
				in.Status.Phase = corev1alpha1.InstancePhasePending
			},
		},
		{
			name:    "running instance can start requiring client certificates",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"clientAuth":"required"}}`),
			old: func(in *corev1alpha1.Instance) {
				in.Status.ObservedGeneration = 1
				in.Status.Phase = corev1alpha1.InstancePhaseProvisioned
			},
		},
		{
			name:    "TLS disabled at creation",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"mode":"disabled"}}`),
		},
		{
			name:    "TLS cannot be turned off on a created instance",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"mode":"disabled"}}`),
			old:     func(in *corev1alpha1.Instance) { in.Status.ObservedGeneration = 1 },
			want:    []string{"spec.parameters.tls.mode"},
		},
		{
			name:    "TLS cannot be turned on on a created instance",
			fixture: replicationFixture,
			old: func(in *corev1alpha1.Instance) {
				instanceParameters(`{"tls":{"mode":"disabled"}}`)(in)
				in.Status.ObservedGeneration = 1
			},
			want: []string{"spec.parameters.tls.mode"},
		},
		{
			// Its mode is checked against the ValkeyCluster instead.
			name:    "instance of an earlier release moves TLS to spec.parameters",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"mode":"disabled"}}`),
			old: func(in *corev1alpha1.Instance) {
				engineParameters(`{"tls":{"mode":"disabled"}}`)(in)
				in.Status.ObservedGeneration = 1
			},
		},
		{
			name:    "a rejected instance can turn TLS on",
			fixture: replicationFixture,
			old: func(in *corev1alpha1.Instance) {
				instanceParameters(`{"tls":{"mode":"disabled","certificateUser":"cn"}}`)(in)
				in.Status.ObservedGeneration = 1
				in.Status.Conditions = []metav1.Condition{{
					Type: corev1alpha1.ConditionReady, Status: metav1.ConditionFalse, Reason: corev1alpha1.ReasonValidationFailed,
				}}
			},
		},
		{
			name:    "the certificate source cannot change on a created instance",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"issuer":{"name":"company-ca","kind":"ClusterIssuer"}}}`),
			old:     func(in *corev1alpha1.Instance) { in.Status.ObservedGeneration = 1 },
			want:    []string{"spec.parameters.tls"},
			warns:   true,
		},
		{
			name:    "the issuer cannot change on a created instance",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"issuer":{"name":"company-ca","kind":"ClusterIssuer"}}}`),
			old: func(in *corev1alpha1.Instance) {
				instanceParameters(`{"tls":{"issuer":{"name":"company-ca"}}}`)(in)
				in.Status.ObservedGeneration = 1
			},
			want:  []string{"spec.parameters.tls"},
			warns: true,
		},
		{
			name:    "additional names can change on a created instance",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"additionalNames":["cache.example.com"]}}`),
			old:     func(in *corev1alpha1.Instance) { in.Status.ObservedGeneration = 1 },
		},
		{
			name:    "issuer and additional names",
			fixture: replicationFixture,
			mutate: instanceParameters(
				`{"tls":{"issuer":{"name":"company-ca","kind":"ClusterIssuer"},"additionalNames":["*.cache.example.com"]}}`),
			warns: true,
		},
		{
			name:    "issuer on Valkey 9.1, which reloads renewed certificates",
			fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				in.Spec.Version = "9.1"
				instanceParameters(`{"tls":{"issuer":{"name":"company-ca"}}}`)(in)
			},
		},
		{
			name:    "certificate of the user on Valkey 9.0 configured to reload it",
			fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				instanceParameters(`{"tls":{"certificateSecretName":"cache-cert"}}`)(in)
				engineParameters(`{"config":{"tls-auto-reload-interval":"60"}}`)(in)
			},
		},
		{
			name:    "certificate of the user on Valkey 9.0",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"certificateSecretName":"cache-cert"}}`),
			warns:   true,
		},
		{
			name:    "both an issuer and a certificate Secret",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"certificateSecretName":"cache-cert","issuer":{"name":"company-ca"}}}`),
			want:    []string{"spec.parameters.tls.issuer"},
			warns:   true,
		},
		{
			name:    "issuer of cert-manager of an unknown kind",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"issuer":{"name":"company-ca","kind":"VaultIssuer"}}}`),
			want:    []string{"spec.parameters.tls.issuer.kind"},
			warns:   true,
		},
		{
			name:    "external issuer of any kind",
			fixture: replicationFixture,
			mutate: instanceParameters(
				`{"tls":{"issuer":{"name":"company-ca","kind":"AWSPCAClusterIssuer","group":"awspca.cert-manager.io"}}}`),
			warns: true,
		},
		{
			name:    "certificate Secret named like a Secret of the instance",
			fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				instanceParameters(`{"tls":{"certificateSecretName":"` + in.Name + `-conn"}}`)(in)
			},
			want:  []string{"spec.parameters.tls.certificateSecretName"},
			warns: true,
		},
		{
			name:    "additional names with a certificate Secret",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"certificateSecretName":"cache-cert","additionalNames":["cache.example.com"]}}`),
			want:    []string{"spec.parameters.tls.additionalNames"},
			warns:   true,
		},
		{
			name:    "IP address as an additional name",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"additionalNames":["cache.example.com","10.0.0.1"]}}`),
			want:    []string{"spec.parameters.tls.additionalNames[1]"},
		},
		{
			name:    "certificate source with TLS disabled",
			fixture: replicationFixture,
			mutate:  instanceParameters(`{"tls":{"mode":"disabled","issuer":{"name":"company-ca"}}}`),
			want:    []string{"spec.parameters.tls"},
		},
		{
			name:    "name with a dot",
			fixture: replicationFixture,
			mutate:  func(in *corev1alpha1.Instance) { in.Name = "cache.v2" },
			want:    []string{"metadata.name"},
		},
		{
			name:    "existing instance with a dot in its name can still be updated",
			fixture: replicationFixture,
			mutate:  func(in *corev1alpha1.Instance) { in.Name = "cache.v2" },
			old: func(in *corev1alpha1.Instance) {
				in.Name = "cache.v2"
				in.Status.Phase = corev1alpha1.InstancePhaseProvisioned
			},
		},
		{name: "empty engine resources", fixture: replicationFixture, mutate: engineResources(&corev1.ResourceRequirements{})},
		// storage.type (spec 015 D-10): absent storage no longer means in
		// memory, storage.type Ephemeral does.
		{name: "Ephemeral", fixture: replicationFixture, mutate: withStorage(ephemeralStorage())},
		{name: "Ephemeral cluster", fixture: clusterFixture, mutate: withStorage(ephemeralStorage())},
		{name: "Persistent", fixture: replicationFixture, mutate: withStorage(persistentStorage("10Gi"))},
		{
			name: "create without storage", fixture: replicationFixture,
			mutate: withStorage(nil),
			want:   []string{"spec.components[engine].storage"},
		},
		// The CRD refuses a size with Ephemeral. Validate reads it as in
		// memory, like Sync.
		{
			name: "Ephemeral with a size", fixture: replicationFixture,
			mutate: withStorage(&corev1alpha1.Storage{Type: corev1alpha1.StorageTypeEphemeral, Size: resource.MustParse("10Gi")}),
		},
		{
			name: "reconciling a stored Instance without storage warns", fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				withStorage(nil)(in)
				in.ResourceVersion = "1"
			},
			warns: true,
		},
		{
			name: "updating an Instance stored without storage warns", fixture: replicationFixture,
			mutate: withStorage(nil),
			old:    withStorage(nil),
			warns:  true,
		},
		{
			name: "removing Ephemeral storage", fixture: replicationFixture,
			mutate: withStorage(nil),
			old:    withStorage(ephemeralStorage()),
			want:   []string{"spec.components[engine].storage"},
		},
		{name: "growing Persistent storage", fixture: replicationFixture, mutate: withStorage(persistentStorage("20Gi"))},
		// A change between persistence and in memory, in both directions.
		// provider-runtime refuses a change of storage.type, and the CRD
		// the removal of storage; Validate refuses the rest, a size on an
		// Instance stored in memory, with the same field.
		{
			name: "Persistent to Ephemeral", fixture: replicationFixture,
			mutate: withStorage(ephemeralStorage()),
			old:    func(*corev1alpha1.Instance) {},
			want:   []string{"spec.components[engine].storage.type"},
		},
		{
			name: "Ephemeral to Persistent", fixture: replicationFixture,
			old:  withStorage(ephemeralStorage()),
			want: []string{"spec.components[engine].storage.type"},
		},
		{
			name: "removing Persistent storage", fixture: replicationFixture,
			mutate: withStorage(nil),
			old:    func(*corev1alpha1.Instance) {},
			want:   []string{"spec.components[engine].storage.type"},
		},
		{
			name: "Persistent added to an Instance stored without storage", fixture: replicationFixture,
			old:  withStorage(nil),
			want: []string{"spec.components[engine].storage.type"},
		},
		{
			name: "Persistent added to an Instance stored with storage: {}", fixture: replicationFixture,
			old:  withStorage(&corev1alpha1.Storage{Type: corev1alpha1.StorageTypePersistent}),
			want: []string{"spec.components[engine].storage.type"},
		},
		{
			name: "Ephemeral on an Instance stored without storage", fixture: replicationFixture,
			mutate: withStorage(ephemeralStorage()),
			old:    withStorage(nil),
		},
		{
			name: "Ephemeral on an Instance stored with storage: {}", fixture: replicationFixture,
			mutate: withStorage(ephemeralStorage()),
			old:    withStorage(&corev1alpha1.Storage{Type: corev1alpha1.StorageTypePersistent}),
		},
		// A Persistent storage without a size fails the runtime's size
		// check, whether it sets a storage class or not. An Instance stored
		// with one (2.0.0-alpha.2's storage: {}) keeps running in memory:
		// the admission ratchet and SpecOutdated keep it, unchanged.
		{
			name: "storage class without a size", fixture: replicationFixture,
			mutate: withStorage(&corev1alpha1.Storage{StorageClass: new("fast")}),
			want:   []string{"spec.components[engine].storage.size"},
		},
		{
			name: "reconciling a stored storage: {}", fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				withStorage(&corev1alpha1.Storage{Type: corev1alpha1.StorageTypePersistent})(in)
				in.ResourceVersion = "1"
			},
			want: []string{"spec.components[engine].storage.size"},
		},
		{
			name: "engine memory limit", fixture: replicationFixture,
			mutate: engineResources(&corev1.ResourceRequirements{Limits: resourceList("memory", "1Gi")}),
		},
		{
			name: "engine resources without a memory limit", fixture: replicationFixture,
			mutate: engineResources(&corev1.ResourceRequirements{Limits: resourceList("cpu", "1")}),
			want:   []string{"spec.components[engine].resources.limits.memory"},
		},
		{
			name: "engine requests only", fixture: replicationFixture,
			mutate: engineResources(&corev1.ResourceRequirements{Requests: resourceList("memory", "1Gi")}),
			want:   []string{"spec.components[engine].resources.limits.memory"},
		},
		{
			name: "engine request above its limit", fixture: replicationFixture,
			mutate: engineResources(&corev1.ResourceRequirements{
				Requests: resourceList("memory", "2Gi"),
				Limits:   resourceList("memory", "1Gi"),
			}),
			want: []string{"spec.components[engine].resources.requests[memory]"},
		},
		{
			name: "exporter without a memory limit", fixture: replicationFixture,
			mutate: withExporterResources(&corev1.ResourceRequirements{Limits: resourceList("cpu", "100m")}),
		},
		{
			name: "exporter request above its limit", fixture: replicationFixture,
			mutate: withExporterResources(&corev1.ResourceRequirements{
				Requests: resourceList("cpu", "200m"),
				Limits:   resourceList("cpu", "100m"),
			}),
			want: []string{"spec.components[monitoring].resources.requests[cpu]"},
		},
		{
			name: "unchanged resources without a memory limit warn", fixture: replicationFixture,
			mutate: engineResources(&corev1.ResourceRequirements{Requests: resourceList("memory", "1Gi")}),
			old:    engineResources(&corev1.ResourceRequirements{Requests: resourceList("memory", "1Gi")}),
			warns:  true,
		},
		{
			name: "reconciling stored resources without a memory limit warns", fixture: replicationFixture,
			mutate: func(in *corev1alpha1.Instance) {
				engineResources(&corev1.ResourceRequirements{Requests: resourceList("memory", "1Gi")})(in)
				in.ResourceVersion = "1"
			},
			warns: true,
		},
		{
			name: "changing resources must set the memory limit", fixture: replicationFixture,
			mutate: engineResources(&corev1.ResourceRequirements{Requests: resourceList("memory", "2Gi")}),
			old:    engineResources(&corev1.ResourceRequirements{Requests: resourceList("memory", "1Gi")}),
			want:   []string{"spec.components[engine].resources.limits.memory"},
		},
		// The scrape parameters are deprecated and ignored, but earlier UIs
		// wrote them into Instances, so they are still accepted.
		{
			name:    "deprecated scrape parameters, both on",
			fixture: replicationFixture,
			mutate: monitoringParameters(
				`{"metrics":{"prometheus":{"enabled":true},"victoriaMetrics":{"enabled":true}}}`),
		},
		{
			name:    "deprecated scrape parameters, both off",
			fixture: clusterFixture,
			mutate: monitoringParameters(
				`{"metrics":{"prometheus":{"enabled":false},"victoriaMetrics":{"enabled":false}}}`),
		},
		{
			name:    "unknown monitoring parameter",
			fixture: replicationFixture,
			mutate:  monitoringParameters(`{"metrics":{"otel":{"enabled":true}}}`),
			want:    []string{"spec.components[monitoring].parameters.metrics.otel"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := validationtest.Load(t, tt.fixture)
			if tt.mutate != nil {
				tt.mutate(in)
			}
			var old *corev1alpha1.Instance
			if tt.old != nil {
				old = validationtest.Load(t, tt.fixture)
				tt.old(old)
			}

			res := v.Run(in, old)

			var got []string
			for _, err := range res.Errors {
				got = append(got, err.Field)
			}
			assert.Equal(t, tt.want, got, "errors: %v", res.Errors)
			assert.Equal(t, tt.warns, len(res.Warnings) > 0, "warnings: %v", res.Warnings)
		})
	}
}

// A change between persistence and in memory is refused with a message
// that names storage.type, whether provider-runtime refuses it, as a change
// of type, or Validate does, as a size on an Instance stored before
// storage.type. The CRD refuses the removal of persistent storage first;
// Validate refuses it too.
func TestValidateStorageChangeNamesStorageType(t *testing.T) {
	t.Parallel()
	v := validationtest.New(t, New(Options{}), providerSpecPath)
	tests := []struct {
		name     string
		was, now *corev1alpha1.Storage
	}{
		{name: "Persistent to Ephemeral", was: persistentStorage("10Gi"), now: ephemeralStorage()},
		{name: "Ephemeral to Persistent", was: ephemeralStorage(), now: persistentStorage("10Gi")},
		{name: "Persistent removed", was: persistentStorage("10Gi")},
		{name: "no storage to Persistent", now: persistentStorage("10Gi")},
		{name: "storage: {} to Persistent", was: &corev1alpha1.Storage{Type: corev1alpha1.StorageTypePersistent}, now: persistentStorage("10Gi")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			old := validationtest.Load(t, replicationFixture)
			withStorage(tt.was)(old)
			in := validationtest.Load(t, replicationFixture)
			withStorage(tt.now)(in)

			res := v.Run(in, old)
			require.Len(t, res.Errors, 1, "errors: %v", res.Errors)
			assert.Equal(t, "spec.components[engine].storage.type", res.Errors[0].Field)
			assert.Contains(t, res.Errors[0].Detail, "storage.type")
		})
	}
}

// TestValidateClusterNameLength checks that the name leaves room for the
// shard and node indexes in the names of the instance's StatefulSets.
func TestValidateClusterNameLength(t *testing.T) {
	t.Parallel()
	v := validationtest.New(t, New(Options{}), providerSpecPath)

	tests := []struct {
		name     string
		nameLen  int
		fixture  string
		shards   int
		replicas *int32
		want     []string
	}{
		{name: "replication without replicas at the limit", nameLen: 41, fixture: replicationFixture},
		{name: "replication without replicas over the limit", nameLen: 42, fixture: replicationFixture, want: []string{"metadata.name"}},
		{name: "replication with 9 replicas at the limit", nameLen: 41, fixture: replicationFixture, replicas: new(int32(9))},
		{name: "a 10th replica takes a character", nameLen: 41, fixture: replicationFixture, replicas: new(int32(10)), want: []string{"metadata.name"}},
		{name: "10 shards at the limit", nameLen: 41, fixture: clusterFixture, shards: 10, replicas: new(int32(1))},
		{name: "11 shards take a character", nameLen: 41, fixture: clusterFixture, shards: 11, replicas: new(int32(1)), want: []string{"metadata.name"}},
		{name: "11 shards at the limit", nameLen: 40, fixture: clusterFixture, shards: 11, replicas: new(int32(1))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := validationtest.Load(t, tt.fixture)
			in.Name = strings.Repeat("v", tt.nameLen)
			if tt.shards > 0 {
				in.Spec.Topology.Parameters = &runtime.RawExtension{Raw: fmt.Appendf(nil, `{"numShards":%d}`, tt.shards)}
			}
			component(common.ComponentEngine, func(c *corev1alpha1.ComponentSpec) { c.Replicas = tt.replicas })(in)

			res := v.Run(in, nil)

			var got []string
			for _, err := range res.Errors {
				got = append(got, err.Field)
			}
			assert.Equal(t, tt.want, got, "errors: %v", res.Errors)
		})
	}
}
