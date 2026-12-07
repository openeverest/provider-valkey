// Copyright 2026 the OpenEverest contributors.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	core "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	apiextensions "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

func TestValkeyReferenceMatchesGeneratedSpec(t *testing.T) {
	root := filepath.Join("..", "..")
	out := filepath.Join(t.TempDir(), "reference.md")
	if err := generate(filepath.Join(root, definitionFile), filepath.Join(root, providerFile), out); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	committed, err := os.ReadFile(filepath.Join(root, referenceFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, committed) {
		t.Fatal("docs/reference.md is out of date; run make generate")
	}
	for _, want := range []string{
		"Select a bundle with `spec.version` (default `",
		"| `cluster` | `engine` | `valkey` | no |",
		"| `replication` | `monitoring` | `exporter` | yes |",
		"`map[string]string`",
		"#### `tls.issuer.name`\n\n`string` · required",
		"### `numShards`\n\n`integer (int32)` · minimum 3",
		"&lt;instance&gt;-tls-server",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("missing %q from reference", want)
		}
	}
}

func TestRenderReportsUndocumentedNestedParameter(t *testing.T) {
	spec := core.ProviderSpec{
		ParametersSchema: &common.ParametersSchema{OpenAPIV3Schema: &apiextensions.JSONSchemaProps{
			Properties: map[string]apiextensions.JSONSchemaProps{
				"tls": {
					Description: "TLS settings.",
					Properties:  map[string]apiextensions.JSONSchemaProps{"mode": {Type: "string", Description: "  "}},
				},
			},
		}},
	}
	doc, err := render("valkey", spec)
	if err == nil || !strings.Contains(err.Error(), "spec.parameters.tls.mode") || doc != nil {
		t.Fatalf("render() = %q, %v; want error identifying the undocumented field", doc, err)
	}
}
