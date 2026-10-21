// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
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

// ─── runcrate_environment ───────────────────────────────────────────────────

func environmentConfig(f *fakeAPI, name string) string {
	return f.providerConfig() + fmt.Sprintf(`
resource "runcrate_environment" "e" {
  name = %q
}
`, name)
}

func TestUnitEnvironment(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "runcrate_environment.e"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:            environmentConfig(f, "staging"),
				ConfigStateChecks: []statecheck.StateCheck{expectString(addr, "id", "env-1"), statecheck.ExpectKnownValue(addr, tfjsonpath.New("is_default"), knownvalue.Bool(false))},
			},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true},
			{
				// Renaming is in place.
				Config:            environmentConfig(f, "staging-eu"),
				ConfigPlanChecks:  expectAction(addr, plancheck.ResourceActionUpdate),
				ConfigStateChecks: []statecheck.StateCheck{expectString(addr, "id", "env-1"), expectString(addr, "name", "staging-eu")},
			},
			{
				PreConfig:        func() { f.lock(func() { delete(f.envs, "env-1") }) },
				Config:           environmentConfig(f, "staging-eu"),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionCreate),
			},
		},
	})
}

func TestUnitEnvironmentWithAPIKeyIsRefused(t *testing.T) {
	f := newFakeAPI(t)
	f.apiKey = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: environmentConfig(f, "staging"), ExpectError: errRe("403 (forbidden): API keys cannot create environments")},
			{Config: environmentConfig(f, "Bad_Name"), ExpectError: regexp.MustCompile(`must be lowercase letters`)},
		},
	})
}

// ─── runcrate_firewall_rule ─────────────────────────────────────────────────

func firewallConfig(f *fakeAPI, env, sources, extra string) string {
	return f.providerConfig() + fmt.Sprintf(`
resource "runcrate_firewall_rule" "r" {
  environment_id = %q
  protocol       = "tcp"
  port_from      = 8080
  sources        = %s
  %s
}
`, env, sources, extra)
}

func TestUnitFirewallRule(t *testing.T) {
	f := newFakeAPI(t)
	f.envs["env-other"] = f.envs["env-main"]
	const addr = "runcrate_firewall_rule.r"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// "anywhere" and a bare IP are stored as CIDRs; the configured spelling stays.
				Config: firewallConfig(f, "current", `["anywhere", "198.51.100.4"]`, ""),
				ConfigStateChecks: []statecheck.StateCheck{
					expectString(addr, "id", "rule-1"),
					expectInt(addr, "port_to", 8080),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("sources"), knownvalue.SetExact([]knownvalue.Check{
						knownvalue.StringExact("anywhere"), knownvalue.StringExact("198.51.100.4"),
					})),
				},
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     "current/rule-1",
				ImportStateVerify: true,
				// Imported sources are the API's CIDRs.
				ImportStateVerifyIgnore: []string{"sources"},
			},
			{
				// A range, a description and narrower sources change in place.
				Config: firewallConfig(f, "current", `["203.0.113.0/24"]`, `port_to = 8090
  description = "web"`),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionUpdate),
				ConfigStateChecks: []statecheck.StateCheck{
					expectString(addr, "id", "rule-1"), expectInt(addr, "port_to", 8090), expectString(addr, "description", "web"),
				},
			},
			{
				// Another environment replaces the rule.
				Config:           firewallConfig(f, "env-other", `["203.0.113.0/24"]`, ""),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
			},
			{
				PreConfig:        func() { f.lock(func() { f.rules["env-other"] = nil }) },
				Config:           firewallConfig(f, "env-other", `["203.0.113.0/24"]`, ""),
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
			{Config: firewallConfig(f, "current", `["10.0.0.1/8"]`, ""), ExpectError: errRe(`has address bits set past /8; did you mean 10.0.0.0/8?`)},
			{Config: firewallConfig(f, "current", `["anywhere"]`, "port_to = 80"), ExpectError: errRe("port_to must be at least port_from")},
			{Config: firewallConfig(f, "missing", `["anywhere"]`, ""), ExpectError: errRe("404 (not_found): Environment not found")},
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
  environment_id = "current"
  protocol       = "tcp"
  port_from      = 7681
  sources        = ["anywhere"]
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
	f.failNextPost("/storage", 402, "insufficient_credits", "Insufficient credits. Need $0.35 for the first week.")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps:                    []resource.TestStep{{Config: volumeConfig(f, 50), ExpectError: errRe("402 (insufficient_credits): Insufficient credits.")}},
	})
}
