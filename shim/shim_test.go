// SPDX-License-Identifier: MPL-2.0

package shim

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	tfprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/runcrateai/terraform-provider-runcrate/internal/client"
)

func TestNewProviderWithUserAgent(t *testing.T) {
	var gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"key-1","name":"default","public_key":"ssh-ed25519 AAAA test","fingerprint":"SHA256:abc"}]}`))
	}))
	defer srv.Close()

	const wantUA = "pulumi-runcrate/0.1.0 (+https://www.pulumi.com/registry/packages/runcrate/)"
	p := NewProviderWithUserAgent("0.1.0", wantUA)

	var schemaResp tfprovider.SchemaResponse
	p.Schema(context.Background(), tfprovider.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema error: %v", schemaResp.Diagnostics)
	}

	cfgVal := tftypes.NewValue(tftypes.Object{
		AttributeTypes: map[string]tftypes.Type{
			"api_key":  tftypes.String,
			"base_url": tftypes.String,
		},
	}, map[string]tftypes.Value{
		"api_key":  tftypes.NewValue(tftypes.String, "rc_live_test_key"),
		"base_url": tftypes.NewValue(tftypes.String, srv.URL),
	})

	var cfgResp tfprovider.ConfigureResponse
	p.Configure(context.Background(), tfprovider.ConfigureRequest{
		Config: tfsdk.Config{
			Raw:    cfgVal,
			Schema: schemaResp.Schema,
		},
	}, &cfgResp)
	if cfgResp.Diagnostics.HasError() {
		t.Fatalf("configure error: %v", cfgResp.Diagnostics)
	}

	c, ok := cfgResp.ResourceData.(*client.Client)
	if !ok || c == nil {
		t.Fatalf("expected *client.Client in ResourceData, got %T", cfgResp.ResourceData)
	}
	if _, err := c.ListSSHKeys(context.Background()); err != nil {
		t.Fatalf("ListSSHKeys failed: %v", err)
	}
	if gotUA != wantUA {
		t.Fatalf("User-Agent = %q, want %q", gotUA, wantUA)
	}
}
