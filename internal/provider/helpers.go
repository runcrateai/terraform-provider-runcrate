// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/runcrateai/terraform-provider-runcrate/internal/client"
)

// clientFrom is the configured client, or an error diagnostic when the provider data is wrong.
func clientFrom(data any, diags *diag.Diagnostics) *client.Client {
	if data == nil {
		return nil // The provider is not configured yet (validation).
	}
	c, ok := data.(*client.Client)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("expected *client.Client, got %T; report this to the provider's maintainers", data))
		return nil
	}
	return c
}

// apiError adds an error diagnostic for a failed call.
func apiError(diags *diag.Diagnostics, action string, err error) {
	diags.AddError("Could not "+action, err.Error())
}

// splitID splits an import ID "a/b" into its two parts.
func splitID(id, what string) (string, string, error) {
	parts := strings.Split(id, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("expected an import ID of the form %s, got %q", what, id)
	}
	return parts[0], parts[1], nil
}

func strPtr(v types.String) *string {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	s := v.ValueString()
	return &s
}

func int64Ptr(v types.Int64) *int64 {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	n := v.ValueInt64()
	return &n
}

func strValue(p *string) types.String {
	if p == nil {
		return types.StringNull()
	}
	return types.StringValue(*p)
}

func int64Value(p *int64) types.Int64 {
	if p == nil {
		return types.Int64Null()
	}
	return types.Int64Value(*p)
}

func float64Value(p *float64) types.Float64 {
	if p == nil {
		return types.Float64Null()
	}
	return types.Float64Value(*p)
}

// sameInstant reports whether two RFC 3339 times are the same moment.
func sameInstant(a, b string) bool {
	ta, errA := time.Parse(time.RFC3339Nano, a)
	tb, errB := time.Parse(time.RFC3339Nano, b)
	return errA == nil && errB == nil && ta.Equal(tb)
}

// anywhere is what the API stores for "anywhere": every IPv4 and every IPv6 address.
var anywhere = []string{"0.0.0.0/0", "::/0"}

// normalizeSources turns IPs, CIDRs and "anywhere" into the CIDRs the API stores, de-duplicated
// in order, as the API does. An entry it can't read is returned as an error.
func normalizeSources(in []string) ([]string, error) {
	var out []string
	add := func(s string) {
		for _, have := range out {
			if have == s {
				return
			}
		}
		out = append(out, s)
	}
	for _, raw := range in {
		word := strings.ToLower(strings.TrimSpace(raw))
		if word == "anywhere" || word == "*" {
			for _, c := range anywhere {
				add(c)
			}
			continue
		}
		cidr, err := normalizeCIDR(word)
		if err != nil {
			return nil, err
		}
		add(cidr)
	}
	return out, nil
}

func normalizeCIDR(s string) (string, error) {
	if !strings.Contains(s, "/") {
		addr, err := netip.ParseAddr(s)
		if err != nil {
			return "", fmt.Errorf("%q is not an IP address or CIDR", s)
		}
		return netip.PrefixFrom(addr, addr.BitLen()).String(), nil
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return "", fmt.Errorf("%q is not an IP address or CIDR", s)
	}
	if p.Masked() != p {
		return "", fmt.Errorf("%q has address bits set past /%d; did you mean %s?", s, p.Bits(), p.Masked())
	}
	return p.String(), nil
}

// sameSources reports whether two source lists mean the same set of addresses to the API.
func sameSources(a, b []string) bool {
	na, errA := normalizeSources(a)
	nb, errB := normalizeSources(b)
	if errA != nil || errB != nil || len(na) != len(nb) {
		return false
	}
	set := map[string]bool{}
	for _, s := range na {
		set[s] = true
	}
	for _, s := range nb {
		if !set[s] {
			return false
		}
	}
	return true
}
