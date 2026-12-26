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
	"maps"
	"regexp"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/util/validation/field"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	valkeyv1alpha1 "github.com/valkey-io/valkey-operator/api/v1alpha1"

	"github.com/openeverest/provider-valkey/definition/components"
	"github.com/openeverest/provider-valkey/internal/common"
)

var _ controller.ReferenceValidator = (*Provider)(nil)

var componentsPath = field.NewPath("spec", "components")
var valkeyConfigKey = regexp.MustCompile(`^[a-z0-9._-]+$`)

// Validate checks the rules about the Instance alone. The runtime runs it once
// the Instance matches the topologies, components, versions and parameter
// schemas the Provider declares.
func (p *Provider) Validate(in controller.ValidationInput) controller.ValidationResult {
	instance := in.Instance
	enginePath := componentsPath.Key(common.ComponentEngine)

	engine, ok := instance.Spec.Components[common.ComponentEngine]
	if !ok {
		return controller.ValidationResult{Errors: field.ErrorList{field.Required(enginePath, "")}}
	}

	var errs field.ErrorList
	if in.Old == nil {
		errs = append(errs, validateNameHasNoDot(instance)...)
	}
	if engine.Replicas != nil && *engine.Replicas < 0 {
		errs = append(errs, field.Invalid(enginePath.Child("replicas"), *engine.Replicas, "must not be negative"))
	} else {
		errs = append(errs, validateClusterName(instance, replicasPerShard(instance))...)
	}
	errs = append(errs, validateStorageReclaimPolicy(instance)...)
	tlsErrs, warnings := validateTLS(&in.Provider.Spec, instance)
	errs = append(errs, tlsErrs...)
	warnings = append(warnings, reclaimPolicyWarnings(instance)...)
	errs = append(errs, validateTLSTransition(instance, in.Old)...)
	// Reconciliation validates a stored Instance without an Old object.
	// Do not block it from reconciling what an earlier release accepted:
	// legacy config, or resources from before their rules.
	stored := in.Old == nil && instance.ResourceVersion != ""
	ratchet := func(ruleErrs field.ErrorList, unchanged bool) {
		if unchanged || stored {
			for _, err := range ruleErrs {
				warnings = append(warnings, err.Error())
			}
		} else {
			errs = append(errs, ruleErrs...)
		}
	}
	ratchet(validateEngineConfig(instance),
		in.Old != nil && maps.Equal(engineConfig(instance), engineConfig(in.Old)))
	ratchet(validateResources(instance),
		in.Old != nil && equality.Semantic.DeepEqual(componentsResources(instance), componentsResources(in.Old)))
	ratchet(validateStorage(instance),
		in.Old != nil && equality.Semantic.DeepEqual(instance.Spec.Components[common.ComponentEngine].Storage, in.Old.Spec.Components[common.ComponentEngine].Storage))

	return controller.ValidationResult{Errors: errs, Warnings: warnings}
}

func validateStorageReclaimPolicy(in *corev1alpha1.Instance) field.ErrorList {
	var cfg components.ValkeyEngineConfig
	params := in.Spec.Components[common.ComponentEngine].Parameters
	if params == nil || json.Unmarshal(params.Raw, &cfg) != nil || cfg.StorageReclaimPolicy == "" {
		return nil
	}
	supported := []string{
		string(valkeyv1alpha1.PersistenceReclaimPolicyRetain),
		string(valkeyv1alpha1.PersistenceReclaimPolicyDelete),
	}
	if slices.ContainsFunc(supported, func(p string) bool { return strings.EqualFold(p, cfg.StorageReclaimPolicy) }) {
		return nil
	}
	path := componentsPath.Key(common.ComponentEngine).Child("parameters", "storageReclaimPolicy")
	return field.ErrorList{field.NotSupported(path, cfg.StorageReclaimPolicy, supported)}
}

// reclaimPolicyWarnings warns that storageReclaimPolicy: Retain has no effect
// on an Instance without storage.size: it runs without persistence, so it has
// no volumes to keep. A warning rather than an error, since the policy is
// harmless there.
func reclaimPolicyWarnings(in *corev1alpha1.Instance) []string {
	engine := in.Spec.Components[common.ComponentEngine]
	if engine.Storage != nil && !engine.Storage.Size.IsZero() {
		return nil
	}
	var cfg components.ValkeyEngineConfig
	if engine.Parameters == nil || json.Unmarshal(engine.Parameters.Raw, &cfg) != nil ||
		!strings.EqualFold(cfg.StorageReclaimPolicy, string(valkeyv1alpha1.PersistenceReclaimPolicyRetain)) {
		return nil
	}
	path := componentsPath.Key(common.ComponentEngine).Child("parameters", "storageReclaimPolicy")
	return []string{fmt.Sprintf("%s: Retain has no effect without storage.size: the instance keeps its data "+
		"in memory only, so it has no volumes to keep", path)}
}

// componentsResources returns the resources of every component, by name.
func componentsResources(in *corev1alpha1.Instance) map[string]*corev1.ResourceRequirements {
	resources := make(map[string]*corev1.ResourceRequirements, len(in.Spec.Components))
	for name, component := range in.Spec.Components {
		resources[name] = component.Resources
	}
	return resources
}

// validateResources checks the resources of the components. resources is
// replaced as a whole, so an engine that sets any must set its memory limit:
// a Valkey server without one grows until the node runs out of memory.
// resources: {} sets none on purpose. No request may exceed its limit.
func validateResources(in *corev1alpha1.Instance) field.ErrorList {
	var errs field.ErrorList
	for _, name := range slices.Sorted(maps.Keys(in.Spec.Components)) {
		resources := in.Spec.Components[name].Resources
		if resources == nil {
			continue
		}
		path := componentsPath.Key(name).Child("resources")
		if name == common.ComponentEngine && !isEmptyResources(resources) {
			if _, ok := resources.Limits[corev1.ResourceMemory]; !ok {
				errs = append(errs, field.Required(path.Child("limits", "memory"),
					"resources replaces the default as a whole, so set the memory limit with any other resource, or set resources: {} for no requests and no limits"))
			}
		}
		for _, resource := range slices.Sorted(maps.Keys(resources.Requests)) {
			request := resources.Requests[resource]
			if limit, ok := resources.Limits[resource]; ok && request.Cmp(limit) > 0 {
				errs = append(errs, field.Invalid(path.Child("requests").Key(string(resource)), request.String(),
					fmt.Sprintf("must be less than or equal to the %s limit, %s", resource, limit.String())))
			}
		}
	}
	return errs
}

// validateStorage rejects a storage class without a size: without
// storage.size the instance runs without persistence, so the class would be
// ignored.
func validateStorage(in *corev1alpha1.Instance) field.ErrorList {
	storage := in.Spec.Components[common.ComponentEngine].Storage
	if storage == nil || storage.StorageClass == nil || !storage.Size.IsZero() {
		return nil
	}
	return field.ErrorList{field.Required(componentsPath.Key(common.ComponentEngine).Child("storage", "size"),
		"storageClass needs a size: without storage.size the instance runs without persistence")}
}

// isEmptyResources reports whether resources sets no requests, no limits
// and no claims: resources: {}.
func isEmptyResources(resources *corev1.ResourceRequirements) bool {
	return len(resources.Requests) == 0 && len(resources.Limits) == 0 && len(resources.Claims) == 0
}

func validateEngineConfig(in *corev1alpha1.Instance) field.ErrorList {
	cfg := engineConfig(in)
	path := componentsPath.Key(common.ComponentEngine).Child("parameters", "config")
	var errs field.ErrorList
	if len(cfg) > 1000 {
		errs = append(errs, field.TooMany(path, len(cfg), 1000))
	}
	for key := range cfg {
		if !valkeyConfigKey.MatchString(key) {
			errs = append(errs, field.Invalid(path.Key(key), key, "must contain only lowercase letters, digits, '.', '_' or '-'"))
		} else if slices.Contains(valkeyv1alpha1.ReservedConfigKeys, key) {
			errs = append(errs, field.Forbidden(path.Key(key), fmt.Sprintf("%q is managed by the operator", key)))
		}
	}
	return errs
}

// ValidateReferences checks the rules that read the cluster: the running
// ValkeyCluster, the cert-manager Certificate of an issuer, the Secret of
// certificateSecretName and the instance's CA key.
func (p *Provider) ValidateReferences(c *controller.Context) (field.ErrorList, error) {
	errs, err := validateTLSReferences(c)
	if err != nil {
		return nil, err
	}
	storageErrs, err := validateStorageReferences(c)
	if err != nil {
		return nil, err
	}
	return append(errs, storageErrs...), nil
}

// validateStorageReferences keeps persistence as the instance was created
// with it: valkey-operator can neither add a volume to an existing cluster
// nor remove one, so every Sync would fail.
func validateStorageReferences(c *controller.Context) (field.ErrorList, error) {
	live, err := liveCluster(c)
	if err != nil || live == nil {
		return nil, err
	}
	engine := c.Instance().Spec.Components[common.ComponentEngine]
	sized := engine.Storage != nil && !engine.Storage.Size.IsZero()
	path := componentsPath.Key(common.ComponentEngine).Child("storage", "size")
	switch {
	case sized && live.Spec.Persistence == nil:
		return field.ErrorList{field.Forbidden(path,
			"this instance was created without persistence, and valkey-operator cannot add it to an existing cluster: "+
				"to keep the data on a volume, recreate the instance with storage.size set")}, nil
	case !sized && live.Spec.Persistence != nil:
		return field.ErrorList{field.Required(path,
			"this instance was created with persistence, and valkey-operator cannot remove it from an existing cluster: "+
				"set storage.size, at least "+live.Spec.Persistence.Size.String())}, nil
	}
	return nil, nil
}

// validateNameHasNoDot mirrors the valkey-operator rule, from v0.9.0, that
// rejects a new ValkeyCluster whose name contains a dot: its headless Service
// valkey-<name> cannot carry one. Like the operator, it checks creates only,
// so an existing instance can still be updated or deleted.
func validateNameHasNoDot(in *corev1alpha1.Instance) field.ErrorList {
	if !strings.Contains(in.Name, ".") {
		return nil
	}
	return field.ErrorList{field.Invalid(field.NewPath("metadata", "name"), in.Name,
		"must not contain '.': the Valkey Service names are derived from it")}
}
