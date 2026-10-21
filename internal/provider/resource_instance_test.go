// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/aeonmindai/terraform-provider-runcrate/internal/client"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func instanceConfig(f *fakeAPI, name string, maxRuntime int) string {
	return f.providerConfig() + fmt.Sprintf(`
data "runcrate_instance_types" "a4000" {
  gpu_type = "A4000"
}

resource "runcrate_instance" "i" {
  name                = %q
  instance_type_id    = data.runcrate_instance_types.a4000.instance_types[0].id
  max_runtime_minutes = %d
  env_vars = {
    ZETA  = "last"
    ALPHA = "first"
  }
  startup_commands = ["nvidia-smi"]
}
`, name, maxRuntime)
}

func TestUnitInstance(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "runcrate_instance.i"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			for id, fi := range f.instances {
				if fi.inst.Status != client.StatusTerminated {
					return fmt.Errorf("instance %s is %s after destroy", id, fi.inst.Status)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				// Create waits until the machine runs.
				Config: instanceConfig(f, "trainer", 60),
				ConfigStateChecks: []statecheck.StateCheck{
					expectString(addr, "id", "inst-1"),
					expectString(addr, "status", "running"),
					expectString(addr, "ip", "203.0.113.7"),
					expectString(addr, "gpu_type", "A4000"),
					expectString(addr, "region", "Oslo, Norway"),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("price_per_hour"), knownvalue.Float64Exact(0.2)),
				},
				Check: func(*terraform.State) error {
					// Env values go out as a key-sorted list of { key, value }.
					want := []any{map[string]any{"key": "ALPHA", "value": "first"}, map[string]any{"key": "ZETA", "value": "last"}}
					if got := f.lastInstanceBody["env_vars"]; !reflect.DeepEqual(got, want) {
						return fmt.Errorf("env_vars sent = %v, want %v", got, want)
					}
					if got := f.lastInstanceBody["instance_type_id"]; got != "calm-a4000-1" {
						return fmt.Errorf("instance_type_id sent = %v", got)
					}
					return nil
				},
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"instance_type_id", "env_vars", "startup_commands"},
			},
			{
				// Auto stop changes in place.
				Config:            instanceConfig(f, "trainer", 120),
				ConfigPlanChecks:  expectAction(addr, plancheck.ResourceActionUpdate),
				ConfigStateChecks: []statecheck.StateCheck{expectString(addr, "id", "inst-1"), expectInt(addr, "max_runtime_minutes", 120)},
			},
			{
				// Anything else replaces the machine.
				Config:            instanceConfig(f, "trainer-2", 120),
				ConfigPlanChecks:  expectAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				ConfigStateChecks: []statecheck.StateCheck{expectString(addr, "id", "inst-2"), expectString(addr, "status", "running")},
			},
			{
				// Stopped outside Terraform (its max runtime, a budget): gone from state.
				PreConfig: func() {
					f.lock(func() { f.instances["inst-2"].inst.Status = client.StatusTerminated })
				},
				Config:           instanceConfig(f, "trainer-2", 120),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionCreate),
			},
			{
				PreConfig:        func() { f.lock(func() { delete(f.instances, "inst-3") }) },
				Config:           instanceConfig(f, "trainer-2", 120),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionCreate),
			},
		},
	})
}

func gpuInstanceConfig(f *fakeAPI) string {
	return f.providerConfig() + `
resource "runcrate_instance" "i" {
  name     = "trainer"
  gpu_type = "A4000"
  region   = "oslo-norway-1"
}
`
}

func TestUnitInstanceLaunchFailureIsReportedAndCleanedUp(t *testing.T) {
	f := newFakeAPI(t)
	f.launchFails = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      gpuInstanceConfig(f),
			ExpectError: errRe(`instance inst-1 ended with status "error" before it was running (stop reason: failed)`),
		}},
		CheckDestroy: func(*terraform.State) error {
			if st := f.instances["inst-1"].inst.Status; st != client.StatusTerminated {
				return fmt.Errorf("the failed launch was left %s", st)
			}
			return nil
		},
	})
	if body := f.lastInstanceBody; body["gpu_type"] != "A4000" || body["region"] != "oslo-norway-1" {
		t.Fatalf("body = %v", body)
	}
}

func TestUnitInstanceNoCapacityIsRetried(t *testing.T) {
	f := newFakeAPI(t)
	f.failNextPost("/instances", 503, "service_unavailable", "No 1x A4000 is available right now in oslo-norway-1. Try again in a few minutes, or another GPU.")
	// Out of capacity for a moment: the client retries the 503 and the launch goes through.
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:            gpuInstanceConfig(f),
			ConfigStateChecks: []statecheck.StateCheck{expectString("runcrate_instance.i", "status", "running")},
		}},
	})
}

func TestUnitInstanceLaunchRefusedIsNotRetried(t *testing.T) {
	f := newFakeAPI(t)
	f.failNextPost("/instances", 502, "launch_refused", "The machine was refused for this request.")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      gpuInstanceConfig(f),
			ExpectError: errRe("502 (launch_refused): The machine was refused for this request."),
		}},
	})
	if len(f.instances) != 0 {
		t.Fatalf("a refused launch was retried: %d instances", len(f.instances))
	}
}

func TestUnitInstanceCreateTimeoutTaints(t *testing.T) {
	f := newFakeAPI(t)
	f.pollsToRun = 1 << 30
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: f.providerConfig() + `
resource "runcrate_instance" "i" {
  name     = "slow"
  gpu_type = "A4000"
  timeouts {
    create = "200ms"
  }
}
`,
			ExpectError: errRe("Instance inst-1 was not running after 200ms. It is kept in state as tainted"),
		}},
		// The tainted instance is destroyed at the end of the test.
		CheckDestroy: func(*terraform.State) error {
			if st := f.instances["inst-1"].inst.Status; st != client.StatusTerminated {
				return fmt.Errorf("the timed-out launch was left %s", st)
			}
			return nil
		},
	})
}

// ─── runcrate_instance_link ─────────────────────────────────────────────────

func linkConfig(f *fakeAPI, port int, access string) string {
	return f.providerConfig() + fmt.Sprintf(`
resource "runcrate_instance" "i" {
  name     = "web"
  gpu_type = "A4000"
}

resource "runcrate_instance_link" "l" {
  instance_id = runcrate_instance.i.id
  port        = %d
  %s
}
`, port, access)
}

func TestUnitInstanceLink(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "runcrate_instance_link.l"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: linkConfig(f, 8080, ""),
				ConfigStateChecks: []statecheck.StateCheck{
					expectString(addr, "id", "link-2"),
					expectString(addr, "access", "workspace"),
					expectString(addr, "url", "https://inst-1-8080.links.example"),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("sources"), knownvalue.Null()),
				},
			},
			{ResourceName: addr, ImportState: true, ImportStateId: "inst-1/link-2", ImportStateVerify: true},
			{
				// Access and sources change in place.
				Config: linkConfig(f, 8080, `access = "ips"
  sources = ["198.51.100.4"]`),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionUpdate),
				ConfigStateChecks: []statecheck.StateCheck{
					expectString(addr, "id", "link-2"),
					expectString(addr, "access", "ips"),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("sources"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("198.51.100.4")})),
				},
			},
			{
				// Another port replaces the link.
				Config:           linkConfig(f, 8888, `access = "public"`),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
			},
			{
				PreConfig:        func() { f.lock(func() { f.links["inst-1"] = nil }) },
				Config:           linkConfig(f, 8888, `access = "public"`),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionCreate),
			},
		},
	})
}

func TestUnitInstanceLinkValidation(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: linkConfig(f, 22, ""), ExpectError: errRe("value must be none of")},
			{Config: linkConfig(f, 8080, `access = "ips"`), ExpectError: errRe(`access "ips" needs sources`)},
			{Config: linkConfig(f, 8080, `sources = ["1.2.3.4"]`), ExpectError: errRe(`sources apply only to access "ips"`)},
			{Config: linkConfig(f, 8080, `access = "ips"
  sources = ["anywhere"]`), ExpectError: errRe(`For everyone, use access "public".`)},
		},
	})
}

func TestUnitInstanceLinkConflict(t *testing.T) {
	f := newFakeAPI(t)
	f.failNextPost("/instances/inst-1/links", 409, "conflict", "Port 8080 already has a link")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps:                    []resource.TestStep{{Config: linkConfig(f, 8080, ""), ExpectError: errRe("409 (conflict): Port 8080 already has a link")}},
	})
}
