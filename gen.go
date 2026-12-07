// Package providervalkey contains the //go:generate directive
// for generating the Provider CR spec and its parameter reference.
package providervalkey

//go:generate go tool provider-sdk generate
//go:generate go run ./hack/reference-docs
