// SPDX-License-Identifier: MPL-2.0

package provider

// Acceptance tests run against the live Runcrate API (TF_ACC=1, RUNCRATE_API_KEY). Everything
// they create is destroyed at the end, and checked through the API afterwards. The instance test
// launches one real machine on the lowest-priced GPU, so it also needs RUNCRATE_ACC_INSTANCE=1.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"regexp"
	"sort"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/runcrateai/terraform-provider-runcrate/internal/client"
)

func testAccPreCheck(t *testing.T) {
	t.Helper()
	if os.Getenv(EnvAPIKey) == "" {
		t.Fatal(EnvAPIKey + " must be set for acceptance tests")
	}
}

func accClient(t *testing.T) *client.Client {
	t.Helper()
	c, err := client.New(client.Config{APIKey: os.Getenv(EnvAPIKey), BaseURL: os.Getenv(EnvBaseURL), UserAgent: "terraform-provider-runcrate/acc-test"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// testPublicKeyAcc is a fresh ed25519 public key in OpenSSH format.
func testPublicKeyAcc(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var wire []byte
	for _, part := range [][]byte{[]byte("ssh-ed25519"), pub} {
		wire = binary.BigEndian.AppendUint32(wire, uint32(len(part)))
		wire = append(wire, part...)
	}
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(wire) + " tf-acc"
}

func TestAccDataSources(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
data "runcrate_environment" "current" {}
data "runcrate_secrets" "env" {}
data "runcrate_instance_types" "all" {}
data "runcrate_templates" "all" {}
data "runcrate_storage_regions" "all" {}
`,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.runcrate_environment.current", tfjsonpath.New("id"), knownvalue.NotNull()),
				statecheck.ExpectKnownValue("data.runcrate_secrets.env", tfjsonpath.New("names"), knownvalue.NotNull()),
			},
			Check: resource.ComposeTestCheckFunc(
				nonEmpty("data.runcrate_instance_types.all", "instance_types.#"),
				nonEmpty("data.runcrate_templates.all", "templates.#"),
				nonEmpty("data.runcrate_storage_regions.all", "regions.#"),
			),
		}},
	})
}

var (
	compareSame = compare.ValuesSame()
	httpsRe     = regexp.MustCompile(`^https://`)
)

func nonEmpty(addr, countAttr string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(addr, countAttr, func(v string) error {
		if v == "" || v == "0" {
			return fmt.Errorf("%s.%s is empty", addr, countAttr)
		}
		return nil
	})
}

func TestAccSSHKey(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc")
	key := testPublicKeyAcc(t)
	config := fmt.Sprintf(`
resource "runcrate_ssh_key" "k" {
  name       = %q
  public_key = %q
}
`, name, key)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy:             accCheckSSHKeysGone(t, name),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("runcrate_ssh_key.k", tfjsonpath.New("type"), knownvalue.StringExact("ED25519")),
					statecheck.ExpectKnownValue("runcrate_ssh_key.k", tfjsonpath.New("fingerprint"), knownvalue.NotNull()),
				},
			},
			{ResourceName: "runcrate_ssh_key.k", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"public_key"}},
			// After an import the configured key is taken as is: no replacement.
			{Config: config, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		},
	})
}

func accCheckSSHKeysGone(t *testing.T, names ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		keys, err := accClient(t).ListSSHKeys(context.Background())
		if err != nil {
			return err
		}
		for _, k := range keys {
			for _, n := range names {
				if k.Name == n {
					return fmt.Errorf("SSH key %s (%s) still exists", k.Name, k.ID)
				}
			}
		}
		return nil
	}
}

func TestAccFirewallRule(t *testing.T) {
	const addr = "runcrate_firewall_rule.r"
	config := func(extra string) string {
		return `
data "runcrate_environment" "current" {}

resource "runcrate_firewall_rule" "r" {
  protocol  = "tcp"
  port_from = 9443
  ` + extra + `
}
`
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			rules, err := accClient(t).ListFirewallRules(context.Background(), "current")
			if err != nil {
				return err
			}
			for _, r := range rules {
				if r.PortFrom == 9443 {
					return fmt.Errorf("firewall rule %s on port 9443 still exists", r.ID)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(`sources = ["203.0.113.0/24"]
  description = "tf-acc"`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.CompareValuePairs(addr, tfjsonpath.New("environment_id"), "data.runcrate_environment.current", tfjsonpath.New("id"), compareSame),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("port_to"), knownvalue.Int64Exact(9443)),
				},
			},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true},
			{
				// A range and "anywhere", in place.
				Config: config(`port_to = 9444
  sources = ["anywhere"]
  description = "tf-acc range"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("port_to"), knownvalue.Int64Exact(9444)),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("sources"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("anywhere")})),
				},
			},
			{
				Config: config(`sources = ["anywhere"]
  environment_id = "00000000-0000-0000-0000-000000000000"`),
				PlanOnly:    true,
				ExpectError: errRe("Not the API key's environment"),
			},
		},
	})
}

func TestAccSchedule(t *testing.T) {
	const addr = "runcrate_schedule.s"
	name := acctest.RandomWithPrefix("tf-acc")
	runAt := time.Now().UTC().Add(30 * 24 * time.Hour).Truncate(time.Hour).Format(time.RFC3339)
	config := func(timing string) string {
		return fmt.Sprintf(`
data "runcrate_instance_types" "a4000" {
  gpu_type = "A4000"
}

resource "runcrate_schedule" "s" {
  name    = %q
  kind    = "instance"
  enabled = false
  spec = jsonencode({
    name                = %q
    gpu_type            = "A4000"
    max_runtime_minutes = 5
  })
  %s
}
`, name, name, timing)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			c := accClient(t)
			for _, rs := range s.RootModule().Resources {
				if rs.Type != "runcrate_schedule" {
					continue
				}
				if _, err := c.GetSchedule(context.Background(), rs.Primary.ID); !client.IsNotFound(err) {
					return fmt.Errorf("schedule %s still exists (err %v)", rs.Primary.ID, err)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				// Paused, a month ahead: it never runs.
				Config: config(fmt.Sprintf("run_at = %q", runAt)),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("enabled"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("next_run_at"), knownvalue.Null()),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("max_runtime_minutes"), knownvalue.Int64Exact(5)),
				},
			},
			{ResourceName: addr, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"run_at"}},
			{
				// Switched to a cron in another timezone, still paused, in place.
				Config: config(`cron = "0 3 * * 1"
  timezone = "Europe/London"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("cron"), knownvalue.StringExact("0 3 * * 1")),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("run_at"), knownvalue.Null()),
					statecheck.ExpectKnownValue(addr, tfjsonpath.New("timezone"), knownvalue.StringExact("Europe/London")),
				},
			},
		},
	})
}

// lowestPricedGPU is the lowest-priced launchable option with a GPU.
func lowestPricedGPU(t *testing.T) client.InstanceType {
	t.Helper()
	types, err := accClient(t).ListInstanceTypes(context.Background(), client.InstanceTypeFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var gpus []client.InstanceType
	for _, it := range types {
		if it.GPUCount > 0 {
			gpus = append(gpus, it)
		}
	}
	if len(gpus) == 0 {
		t.Fatal("no GPU option is available")
	}
	sort.SliceStable(gpus, func(i, j int) bool { return gpus[i].HourlyRate < gpus[j].HourlyRate })
	return gpus[0]
}

// TestAccInstance launches one real machine with an SSH key and an HTTPS link on port 8080,
// changes the link in place and destroys everything. A 15 minute max runtime is the backstop.
func TestAccInstance(t *testing.T) {
	if os.Getenv("RUNCRATE_ACC_INSTANCE") != "1" {
		t.Skip("set RUNCRATE_ACC_INSTANCE=1 to launch a real machine")
	}
	testAccPreCheck(t)
	gpu := lowestPricedGPU(t)
	t.Logf("launching %s x%d in %s (%s) at $%.2f/h", gpu.GPUType, gpu.GPUCount, gpu.Region, gpu.ID, gpu.HourlyRate)
	name := acctest.RandomWithPrefix("tf-acc")
	key := testPublicKeyAcc(t)
	start := time.Now()
	var instanceID string

	config := func(link string) string {
		return fmt.Sprintf(`
resource "runcrate_ssh_key" "k" {
  name       = %[1]q
  public_key = %[2]q
}

resource "runcrate_instance" "i" {
  name                = %[1]q
  instance_type_id    = %[3]q
  ssh_key_id          = runcrate_ssh_key.k.id
  max_runtime_minutes = 15

  timeouts {
    create = "7m"
    delete = "3m"
  }
}

resource "runcrate_instance_link" "web" {
  instance_id = runcrate_instance.i.id
  port        = 8080
  %[4]s
}
`, name, key, gpu.ID, link)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			c := accClient(t)
			if instanceID != "" {
				inst, err := c.GetInstance(context.Background(), instanceID)
				if err == nil && inst.Status != client.StatusTerminated {
					return fmt.Errorf("instance %s is %s after destroy", instanceID, inst.Status)
				}
				if err != nil && !client.IsNotFound(err) {
					return err
				}
			}
			live, err := c.ListInstances(context.Background())
			if err != nil {
				return err
			}
			for _, i := range live {
				if i.Name == name {
					return fmt.Errorf("instance %s (%s) is still %s", i.Name, i.ID, i.Status)
				}
			}
			t.Logf("instance test took %s", time.Since(start).Round(time.Second))
			return accCheckSSHKeysGone(t, name)(s)
		},
		Steps: []resource.TestStep{
			{
				Config: config(""),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("runcrate_instance.i", tfjsonpath.New("status"), knownvalue.StringExact("running")),
					statecheck.ExpectKnownValue("runcrate_instance.i", tfjsonpath.New("ip"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue("runcrate_instance_link.web", tfjsonpath.New("access"), knownvalue.StringExact("workspace")),
					statecheck.ExpectKnownValue("runcrate_instance_link.web", tfjsonpath.New("url"), knownvalue.StringRegexp(httpsRe)),
				},
				Check: func(s *terraform.State) error {
					rs := s.RootModule().Resources["runcrate_instance.i"]
					instanceID = rs.Primary.ID
					t.Logf("instance %s running after %s, price_per_hour %s", instanceID, time.Since(start).Round(time.Second), rs.Primary.Attributes["price_per_hour"])
					return nil
				},
			},
			{ResourceName: "runcrate_instance_link.web", ImportState: true, ImportStateVerify: true, ImportStateIdFunc: linkImportID},
			{
				Config: config(`access  = "ips"
  sources = ["203.0.113.10"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("runcrate_instance_link.web", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("runcrate_instance.i", plancheck.ResourceActionNoop),
				}},
			},
		},
	})
}

func linkImportID(s *terraform.State) (string, error) {
	rs, ok := s.RootModule().Resources["runcrate_instance_link.web"]
	if !ok {
		return "", fmt.Errorf("runcrate_instance_link.web not in state")
	}
	return rs.Primary.Attributes["instance_id"] + "/" + rs.Primary.ID, nil
}
