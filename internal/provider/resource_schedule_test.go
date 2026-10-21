// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func scheduleConfig(f *fakeAPI, kind, timing, extra string) string {
	return f.providerConfig() + fmt.Sprintf(`
resource "runcrate_schedule" "s" {
  kind = %q
  spec = jsonencode({
    name                = "nightly"
    gpu_type            = "A4000"
    max_runtime_minutes = 60
  })
  %s
  %s
}
`, kind, timing, extra)
}

func TestUnitSchedule(t *testing.T) {
	f := newFakeAPI(t)
	const addr = "runcrate_schedule.s"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// Created paused; extra spaces in the cron are the API's to collapse.
				Config: scheduleConfig(f, "instance", `cron = "0  2 * * *"`, "enabled = false"),
				ConfigStateChecks: []statecheck.StateCheck{
					expectString(addr, "id", "sched-1"),
					expectString(addr, "name", "nightly"),
					expectString(addr, "timezone", "UTC"),
					expectString(addr, "overlap", "skip"),
					expectString(addr, "cron", "0  2 * * *"),
					expectInt(addr, "max_runtime_minutes", 60),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("next_run_at"), knownvalue.Null()),
				},
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
				// The API spaces the cron its own way.
				ImportStateVerifyIgnore: []string{"cron"},
			},
			{
				// A one-off time in another offset, resumed, in place.
				Config:           scheduleConfig(f, "instance", `run_at = "2026-12-01T03:00:00+01:00"`, `name = "once"`),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionUpdate),
				ConfigStateChecks: []statecheck.StateCheck{
					expectString(addr, "id", "sched-1"),
					expectString(addr, "name", "once"),
					expectString(addr, "run_at", "2026-12-01T03:00:00+01:00"),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("cron"), knownvalue.Null()),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("enabled"), knownvalue.Bool(true)),
				},
				Check: func(*terraform.State) error {
					// The API stores the time in UTC; the configured spelling stays and plans clean.
					if got := *f.schedules["sched-1"].RunAt; got != "2026-12-01T02:00:00.000Z" {
						return fmt.Errorf("stored run_at = %s", got)
					}
					return nil
				},
			},
			{
				// Another kind replaces the schedule.
				Config:           scheduleConfig(f, "job", `run_at = "2026-12-01T03:00:00+01:00"`, `name = "once"`),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
			},
			{
				PreConfig: func() {
					f.lock(func() {
						for id := range f.schedules {
							delete(f.schedules, id)
						}
					})
				},
				Config:           scheduleConfig(f, "job", `run_at = "2026-12-01T03:00:00+01:00"`, `name = "once"`),
				ConfigPlanChecks: expectAction(addr, plancheck.ResourceActionCreate),
			},
		},
	})
}

func TestUnitScheduleValidation(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: scheduleConfig(f, "instance", "", ""), ExpectError: errRe("No attribute specified when one (and only one) of")},
			{
				Config: f.providerConfig() + `
resource "runcrate_schedule" "s" {
  kind = "instance"
  spec = jsonencode({ name = "x", gpu_type = "A4000" })
  cron = "0 2 * * *"
}
`,
				ExpectError: errRe("422 (validation_error): spec: max_runtime_minutes is required for a scheduled instance"),
			},
		},
	})
}

// ─── Data sources ───────────────────────────────────────────────────────────

func TestUnitDataSources(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: f.providerConfig() + `
data "runcrate_instance_types" "h100" {
  gpu_type  = "H100"
  region    = "us-east-5"
  gpu_count = 1
}
data "runcrate_templates" "runners" {
  category = "Model Runners"
}
data "runcrate_templates" "all" {}
data "runcrate_storage_regions" "all" {}
data "runcrate_environment" "current" {}
data "runcrate_secrets" "env" {}
`,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.runcrate_instance_types.h100", tfjsonpath.New("instance_types"), knownvalue.ListExact([]knownvalue.Check{
					knownvalue.ObjectPartial(map[string]knownvalue.Check{
						"id":             knownvalue.StringExact("bold-h100-1"),
						"price_per_hour": knownvalue.Float64Exact(2.5),
						"region":         knownvalue.StringExact("us-east-5"),
					}),
				})),
				statecheck.ExpectKnownValue("data.runcrate_templates.runners", tfjsonpath.New("templates"), knownvalue.ListExact([]knownvalue.Check{
					knownvalue.ObjectPartial(map[string]knownvalue.Check{
						"id":           knownvalue.StringExact("tpl-2"),
						"image":        knownvalue.StringExact("vllm/vllm-openai:latest"),
						"env_var_keys": knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("MODEL"), knownvalue.StringExact("HF_TOKEN")}),
					}),
				})),
				// The key's own environment, though the workspace has two.
				statecheck.ExpectKnownValue("data.runcrate_environment.current", tfjsonpath.New("id"), knownvalue.StringExact("env-main")),
				statecheck.ExpectKnownValue("data.runcrate_environment.current", tfjsonpath.New("name"), knownvalue.StringExact("main")),
				statecheck.ExpectKnownValue("data.runcrate_secrets.env", tfjsonpath.New("names"), knownvalue.ListExact([]knownvalue.Check{
					knownvalue.StringExact("HF_TOKEN"), knownvalue.StringExact("WANDB_PROJECT"),
				})),
				// Every page is read.
				statecheck.ExpectKnownValue("data.runcrate_templates.all", tfjsonpath.New("templates"), knownvalue.ListSizeExact(2)),
				statecheck.ExpectKnownValue("data.runcrate_storage_regions.all", tfjsonpath.New("regions"), knownvalue.ListExact([]knownvalue.Check{
					knownvalue.ObjectExact(map[string]knownvalue.Check{"id": knownvalue.StringExact("137"), "name": knownvalue.StringExact("us-east-1")}),
					knownvalue.ObjectExact(map[string]knownvalue.Check{"id": knownvalue.StringExact("24"), "name": knownvalue.StringExact("eu-west-1")}),
				})),
			},
			Check: func(*terraform.State) error {
				// The filters go to the API.
				for _, want := range []string{"gpu_type=H100", "region=us-east-5", "gpu_count=1"} {
					if !strings.Contains(f.lastQuery, want) {
						return fmt.Errorf("query %q lacks %s", f.lastQuery, want)
					}
				}
				return nil
			},
		}},
	})
}
