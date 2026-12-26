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

	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"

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
		errs = append(errs, validateClusterName(instance, ptr.Deref(engine.Replicas, 0))...)
	}
	errs = append(errs, validateStorageReclaimPolicy(instance)...)
	tlsErrs, warnings := validateTLS(&in.Provider.Spec, instance)
	errs = append(errs, tlsErrs...)
	errs = append(errs, validateTLSTransition(instance, in.Old)...)
	configErrs := validateEngineConfig(instance)
	// Reconciliation validates a stored Instance without an Old object.
	// Do not block it from reconciling unchanged legacy config.
	unchanged := in.Old != nil && maps.Equal(engineConfig(instance), engineConfig(in.Old))
	stored := in.Old == nil && instance.ResourceVersion != ""
	if unchanged || stored {
		for _, err := range configErrs {
			warnings = append(warnings, err.Error())
		}
	} else {
		errs = append(errs, configErrs...)
	}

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
	return validateTLSReferences(c)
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
