// SPDX-License-Identifier: MPL-2.0

// Package shim exposes the Runcrate Terraform Plugin Framework provider for
// static bridges such as pulumi-runcrate.
package shim

import (
	tfprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/runcrateai/terraform-provider-runcrate/internal/provider"
)

// NewProvider returns the provider with the default Terraform User-Agent.
func NewProvider(version string) tfprovider.Provider {
	return provider.New(version)()
}

// NewProviderWithUserAgent returns the provider with an explicit User-Agent header.
func NewProviderWithUserAgent(version, userAgent string) tfprovider.Provider {
	return provider.NewWithUserAgent(version, userAgent)()
}
