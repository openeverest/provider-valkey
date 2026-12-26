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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/cel-go/cel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/openeverest/provider-valkey/internal/common"
)

// uiFields returns every component of the generated UI schema, which holds
// the forms of all topologies, that writes a path.
func uiFields(t *testing.T) []map[string]any {
	t.Helper()
	spec := generatedProviderSpec(t)
	require.NotNil(t, spec.UISchema)
	var schema map[string]any
	require.NoError(t, json.Unmarshal(spec.UISchema.Raw, &schema))
	require.Len(t, schema, len(spec.Topologies))

	var fields []map[string]any
	var walk func(any)
	walk = func(node any) {
		switch n := node.(type) {
		case map[string]any:
			if _, ok := n["path"].(string); ok {
				if _, ok := n["uiType"]; ok {
					fields = append(fields, n)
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
	walk(schema)
	require.NotEmpty(t, fields)
	return fields
}

// resourceField matches the paths of CPU, memory and disk quantities.
var resourceField = regexp.MustCompile(`^spec\.components\.(\w+)\.(?:resources\.(?:limits|requests)\.(cpu|memory)|storage\.(size))$`)

// Resource fields are quantity fields: the form holds a number in the field's
// unit and writes a quantity string, so fractional CPU ("0.5") reaches the
// API as a string it accepts. The engine's CPU is in cores, its memory and
// disk in Gi; the exporter sidecar's CPU is in millicores and its memory in
// Mi. The pre-fill and the smallest value a field offers must be valid
// quantities. The disk has no pre-fill: the default presets keep the data
// in memory. Only the exporter's are required.
func TestUIResourceFieldsAreQuantities(t *testing.T) {
	units := map[string]map[string]string{
		common.ComponentEngine:     {"cpu": "", "memory": "Gi", "size": "Gi"},
		common.ComponentMonitoring: {"cpu": "m", "memory": "Mi"},
	}
	unitLabels := map[string]map[string]string{
		common.ComponentEngine:     {"cpu": "CPU"},
		common.ComponentMonitoring: {"cpu": "mCPU"},
	}

	var checked int
	for _, field := range uiFields(t) {
		path := field["path"].(string)
		m := resourceField.FindStringSubmatch(path)
		if m == nil {
			continue
		}
		checked++
		component, kind := m[1], m[2]+m[3]

		require.Equal(t, "quantity", field["uiType"], path)
		params, _ := field["fieldParams"].(map[string]any)
		validation, _ := field["validation"].(map[string]any)
		assert.NotContains(t, params, "badge", path)
		assert.NotContains(t, params, "badgeToApi", path)

		want, ok := units[component][kind]
		require.True(t, ok, "%s: no unit expected for this field", path)
		unit, _ := params["unit"].(string)
		assert.Equal(t, want, unit, path)
		if label, ok := unitLabels[component][kind]; ok {
			assert.Equal(t, label, params["unitLabel"], path)
		}

		// Absent engine resources mean no limits, and the disk is absent
		// with storage.type Ephemeral, so the form requires none of them: a
		// required one would also keep it from editing an Instance that
		// leaves the field out. The disk's own rules ask for it when the
		// storage is Persistent. The exporter's limits are the exception: they are what makes
		// switching the metrics toggle on add the monitoring component.
		if component == common.ComponentMonitoring {
			assert.Equal(t, true, validation["required"], "%s carries the metrics toggle", path)
		} else {
			assertNotRequired(t, validation, path)
		}

		values := []any{validation["min"]}
		if kind == "size" {
			assert.NotContains(t, params, "defaultValue", "%s: the default presets keep the data in memory", path)
		} else {
			values = append(values, params["defaultValue"])
		}
		for _, v := range values {
			n, ok := v.(float64)
			require.True(t, ok, "%s needs a numeric defaultValue and min", path)
			q, err := resource.ParseQuantity(strconv.FormatFloat(n, 'f', -1, 64) + unit)
			if assert.NoError(t, err, "%s writes %v%s", path, n, unit) {
				assert.Positive(t, q.Sign(), "%s writes %v%s", path, n, unit)
			}
		}
	}
	// CPU, memory and disk of the engine and CPU and memory of the exporter,
	// in both topologies.
	assert.Equal(t, 10, checked)
}

// assertNotRequired checks that a field whose absence is documented is not
// required by the form, in any mode.
func assertNotRequired(t *testing.T, validation map[string]any, path string) {
	t.Helper()
	rules := []any{validation}
	if modes, ok := validation["modes"].(map[string]any); ok {
		for _, mode := range modes {
			rules = append(rules, mode)
		}
	}
	for _, rule := range rules {
		r, _ := rule.(map[string]any)
		assert.NotEqual(t, true, r["required"], "%s may be absent, so the form must not require it", path)
	}
}

// The storage class may be absent: the cluster's default class applies.
func TestUIStorageClassIsOptional(t *testing.T) {
	var checked int
	for _, field := range uiFields(t) {
		path := field["path"].(string)
		if !strings.HasSuffix(path, ".storage.storageClass") {
			continue
		}
		checked++
		validation, _ := field["validation"].(map[string]any)
		assertNotRequired(t, validation, path)
	}
	assert.Equal(t, 2, checked)
}

var celPath = regexp.MustCompile(`(?:original\.)?(spec(?:\.\w+)+)`)

// setPath stores value at a dotted path, creating the maps on the way.
func setPath(obj map[string]any, path string, value any) {
	parts := strings.Split(path, ".")
	for _, p := range parts[:len(parts)-1] {
		next, ok := obj[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			obj[p] = next
		}
		obj = next
	}
	obj[parts[len(parts)-1]] = value
}

// Edit rules compare a field with its original value. Quantity fields read
// both as numbers in the field's unit, whole (10) or not (10.5); a value that
// reaches CEL as a string ("10", as number fields with a badge were read)
// must not fail with "no such overload" either, which would keep Save
// disabled.
func TestUIEditRulesAcceptStringAndNumberValues(t *testing.T) {
	env, err := cel.NewEnv(
		cel.Variable("spec", cel.DynType),
		cel.Variable("original", cel.DynType),
	)
	require.NoError(t, err)

	var rules []string
	for _, field := range uiFields(t) {
		validation, _ := field["validation"].(map[string]any)
		modes, _ := validation["modes"].(map[string]any)
		edit, _ := modes["edit"].(map[string]any)
		for _, list := range []any{validation["celExpressions"], edit["celExpressions"]} {
			exprs, _ := list.([]any)
			for _, e := range exprs {
				if expr, _ := e.(map[string]any)["celExpr"].(string); strings.Contains(expr, "original.") {
					rules = append(rules, expr)
				}
			}
		}
	}
	require.NotEmpty(t, rules)

	eval := func(expr string, form, original any) (any, error) {
		ast, iss := env.Compile(expr)
		require.NoError(t, iss.Err(), expr)
		prg, err := env.Program(ast)
		require.NoError(t, err)
		vars := map[string]any{"original": map[string]any{}}
		// A has() guard names a prefix of a compared path: set the leaves only.
		var paths []string
		for _, m := range celPath.FindAllStringSubmatch(expr, -1) {
			paths = append(paths, m[1])
		}
		for _, path := range paths {
			if slices.ContainsFunc(paths, func(other string) bool { return strings.HasPrefix(other, path+".") }) {
				continue
			}
			setPath(vars, path, form)
			setPath(vars["original"].(map[string]any), path, original)
		}
		out, _, err := prg.Eval(vars)
		if err != nil {
			return nil, err
		}
		return out.Value(), nil
	}

	for _, expr := range rules {
		for _, tc := range []struct {
			form, original any
			want           bool
		}{
			{"10", 10, true},
			{10, 10, true},
			{int64(11), int64(10), true},
			{10.5, int64(10), true},
			{"9", 10, false},
			{9, 10, false},
			{9.5, int64(10), false},
		} {
			got, err := eval(expr, tc.form, tc.original)
			if assert.NoError(t, err, "%s with %#v vs %#v", expr, tc.form, tc.original) {
				assert.Equal(t, tc.want, got, "%s with %#v vs %#v", expr, tc.form, tc.original)
			}
		}
	}
}

// celRules returns the CEL rules of a field that apply in the form mode,
// the shared ones and the mode's own, like the form does.
func celRules(field map[string]any, mode string) []map[string]any {
	validation, _ := field["validation"].(map[string]any)
	modes, _ := validation["modes"].(map[string]any)
	branch, _ := modes[mode].(map[string]any)
	var rules []map[string]any
	for _, list := range []any{validation["celExpressions"], branch["celExpressions"]} {
		exprs, _ := list.([]any)
		for _, e := range exprs {
			rules = append(rules, e.(map[string]any))
		}
	}
	return rules
}

// The create form chooses storage.type, Ephemeral or Persistent, which edit
// shows but cannot change (spec 015 D-10, openeverest/openeverest#4143). The
// disk and the storage class follow it: Ephemeral takes neither, as the CRD
// says, and Persistent needs a disk.
func TestUIStorageType(t *testing.T) {
	env, err := cel.NewEnv(cel.Variable("spec", cel.DynType))
	require.NoError(t, err)
	// valid reports whether every rule accepts the engine's storage.
	valid := func(t *testing.T, rules []map[string]any, storage map[string]any) bool {
		t.Helper()
		engine := map[string]any{"replicas": 1}
		if storage != nil {
			engine["storage"] = storage
		}
		vars := map[string]any{"spec": map[string]any{"components": map[string]any{"engine": engine}}}
		for _, rule := range rules {
			ast, iss := env.Compile(rule["celExpr"].(string))
			require.NoError(t, iss.Err(), rule["celExpr"])
			prg, err := env.Program(ast)
			require.NoError(t, err)
			out, _, err := prg.Eval(vars)
			require.NoError(t, err, rule["celExpr"])
			if out.Value() != true {
				return false
			}
		}
		return true
	}

	var types, disks, classes int
	for _, field := range uiFields(t) {
		path := field["path"].(string)
		switch path {
		case "spec.components.engine.storage.type":
			types++
			assert.Equal(t, "select", field["uiType"], path)
			params, _ := field["fieldParams"].(map[string]any)
			var values []string
			options, _ := params["options"].([]any)
			for _, o := range options {
				values = append(values, o.(map[string]any)["value"].(string))
			}
			assert.ElementsMatch(t, []string{"Ephemeral", "Persistent"}, values, path)
			modes, _ := params["modes"].(map[string]any)
			edit, _ := modes["edit"].(map[string]any)
			assert.Equal(t, true, edit["disabled"], "%s cannot change after create", path)
		case "spec.components.engine.storage.size":
			disks++
			create, edit := celRules(field, "new"), celRules(field, "edit")
			assert.True(t, valid(t, create, map[string]any{"type": "Ephemeral"}), "Ephemeral without a disk")
			assert.False(t, valid(t, create, map[string]any{"type": "Ephemeral", "size": 10}), "Ephemeral with a disk")
			assert.True(t, valid(t, create, map[string]any{"type": "Persistent", "size": 10}), "Persistent with a disk")
			assert.False(t, valid(t, create, map[string]any{"type": "Persistent"}), "Persistent without a disk")
			// An Instance stored without storage stays editable: the
			// create-only rule does not apply. The edit rule comparing
			// with the original has its own test.
			for _, rule := range edit {
				if !strings.Contains(rule["celExpr"].(string), "original.") {
					assert.True(t, valid(t, []map[string]any{rule}, nil), "edit of an Instance without storage: %s", rule["celExpr"])
				}
			}
		case "spec.components.engine.storage.storageClass":
			classes++
			rules := celRules(field, "new")
			assert.True(t, valid(t, rules, map[string]any{"type": "Persistent", "size": 10, "storageClass": "fast"}))
			assert.True(t, valid(t, rules, map[string]any{"type": "Ephemeral"}))
			assert.False(t, valid(t, rules, map[string]any{"type": "Ephemeral", "storageClass": "fast"}))
		}
	}
	assert.Equal(t, 2, types, "a storage type select in both topologies")
	assert.Equal(t, 2, disks)
	assert.Equal(t, 2, classes)
}
