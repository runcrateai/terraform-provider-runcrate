// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func expectAction(addr string, action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, action)}}
}

func expectString(addr, attr, want string) statecheck.StateCheck {
	return statecheck.ExpectKnownValue(addr, tfjsonpath.New(attr), knownvalue.StringExact(want))
}

func expectInt(addr, attr string, want int64) statecheck.StateCheck {
	return statecheck.ExpectKnownValue(addr, tfjsonpath.New(attr), knownvalue.Int64Exact(want))
}

// ─── runcrate_firewall_rule ─────────────────────────────────────────────────

func firewallConfig(f *fakeAPI, sources, extra string) string {
	return f.providerConfig() + fmt.Sprintf(`
resource "runcrate_firewall_rule" "r" {
  protocol  = "tcp"
  port_from = 8080
  sources   = %s
  %s
}
`, sources, extra)
}

func TestUnitFirewallRule(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "runcrate_firewall_rule.r"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// "anywhere" and a bare IP are stored as CIDRs; the configured spelling stays.
				Config: firewallConfig(f, `["anywhere", "198.51.100.4"]`, ""),
				ConfigStateChecks: []statecheck.StateCheck{
					expectString(addr, "id", "rule-1"),
					// The rule lands in the API key's environment.
					expectString(addr, "environment_id", "env-main"),
					expectInt(addr, "port_to", 8080),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("sources"), knownvalue.SetExact([]knownvalue.Check{
						knownvalue.StringExact("anywhere"), knownvalue.StringExact("198.51.100.4"),
					})),
				},
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "rule-1",
				ImportStateVerify: true,
				// Imported sources are the API's CIDRs.
				ImportStateVerifyIgnore: []string{"sources"},
			},
			{
				// A range, a description and narrower sources change in place.
				Config: firewallConfig(f, `["203.0.113.0/24"]`, `port_to = 8090
  description = "web"`),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionUpdate),
				ConfigStateChecks: []statecheck.StateCheck{
					expectString(addr, "id", "rule-1"), expectInt(addr, "port_to", 8090), expectString(addr, "description", "web"),
				},
			},
			{
				// Naming the API key's own environment changes nothing.
				Config: firewallConfig(f, `["203.0.113.0/24"]`, `port_to = 8090
  description = "web"
  environment_id = "env-main"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				// Another environment fails at plan time.
				Config:      firewallConfig(f, `["203.0.113.0/24"]`, `environment_id = "env-other"`),
				PlanOnly:    true,
				ExpectError: errRe(`This API key manages environment "main" (env-main), so its firewall rules can only be managed there.`),
			},
			{
				PreConfig:        func() { f.lock(func() { f.rules["env-main"] = nil }) },
				Config:           firewallConfig(f, `["203.0.113.0/24"]`, ""),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionCreate),
			},
		},
	})
}

func TestUnitFirewallRuleValidation(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: firewallConfig(f, `["10.0.0.1/8"]`, ""), ExpectError: errRe(`has address bits set past /8; did you mean 10.0.0.0/8?`)},
			{Config: firewallConfig(f, `["anywhere"]`, "port_to = 80"), ExpectError: errRe("port_to must be at least port_from")},
			{Config: firewallConfig(f, `["anywhere"]`, `environment_id = "missing"`), ExpectError: errRe("Not the API key's environment")},
		},
	})
}

func TestUnitFirewallRuleReservedPort(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: f.providerConfig() + `
resource "runcrate_firewall_rule" "r" {
  protocol  = "tcp"
  port_from = 7681
  sources   = ["anywhere"]
}
`,
			ExpectError: errRe("Port 7681 is used by the web terminal and can't be opened."),
		}},
	})
}

// ─── runcrate_volume ────────────────────────────────────────────────────────

func volumeConfig(f *fakeAPI, size int) string {
	return f.providerConfig() + fmt.Sprintf(`
resource "runcrate_volume" "v" {
  name    = "datasets"
  size_gb = %d
  region  = "us-east-1"
}
`, size)
}

func TestUnitVolume(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "runcrate_volume.v"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:            volumeConfig(f, 50),
				ConfigStateChecks: []statecheck.StateCheck{expectString(addr, "id", "vol-1"), expectString(addr, "status", "active")},
			},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true},
			{
				// Growing is in place.
				Config:            volumeConfig(f, 100),
				ConfigPlanChecks:  expectAction(addr, plancheck.ResourceActionUpdate),
				ConfigStateChecks: []statecheck.StateCheck{expectString(addr, "id", "vol-1"), expectInt(addr, "size_gb", 100)},
			},
			{
				// Shrinking replaces the volume.
				Config:            volumeConfig(f, 20),
				ConfigPlanChecks:  expectAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				ConfigStateChecks: []statecheck.StateCheck{expectString(addr, "id", "vol-2")},
			},
			{
				PreConfig:        func() { f.lock(func() { delete(f.volumes, "vol-2") }) },
				Config:           volumeConfig(f, 20),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionCreate),
			},
		},
	})
}

func TestUnitVolumeInsufficientCredits(t *testing.T) {
	f := newFakeAPI(t)
	f.failNextPost("/storage", 402, "insufficient_credits", "Insufficient credits for the first week.")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps:                    []resource.TestStep{{Config: volumeConfig(f, 50), ExpectError: errRe("402 (insufficient_credits): Insufficient credits for the first week.")}},
	})
}
