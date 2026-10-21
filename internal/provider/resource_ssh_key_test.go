// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"regexp"
	"testing"

	"github.com/aeonmindai/terraform-provider-runcrate/internal/client"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const testPublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl unit@test"

func sshKeyConfig(f *fakeAPI, name string) string {
	return f.providerConfig() + `
resource "runcrate_ssh_key" "k" {
  name       = "` + name + `"
  public_key = "` + testPublicKey + `"
}
`
}

func TestUnitSSHKey(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: sshKeyConfig(f, "laptop"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("runcrate_ssh_key.k", tfjsonpath.New("id"), knownvalue.StringExact("key-1")),
					// The type is read from the key when not set.
					statecheck.ExpectKnownValue("runcrate_ssh_key.k", tfjsonpath.New("type"), knownvalue.StringExact("ED25519")),
					statecheck.ExpectKnownValue("runcrate_ssh_key.k", tfjsonpath.New("fingerprint"), knownvalue.StringExact("fp-laptop")),
				},
			},
			{
				// The API never returns the public key.
				ResourceName:            "runcrate_ssh_key.k",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"public_key"},
			},
			{
				// Renaming replaces the key.
				Config: sshKeyConfig(f, "desktop"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("runcrate_ssh_key.k", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("runcrate_ssh_key.k", tfjsonpath.New("id"), knownvalue.StringExact("key-2")),
				},
			},
			{
				// Deleted outside Terraform: removed from state and planned again.
				PreConfig: func() { f.lock(func() { f.sshKeys = nil }) },
				Config:    sshKeyConfig(f, "desktop"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("runcrate_ssh_key.k", plancheck.ResourceActionCreate),
				}},
			},
		},
	})
}

func TestUnitSSHKeyConflictIsReported(t *testing.T) {
	f := newFakeAPI(t)
	f.sshKeys = append(f.sshKeys, &client.SSHKey{ID: "key-0", Name: "laptop"})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      sshKeyConfig(f, "laptop"),
			ExpectError: errRe("409 (conflict): An SSH key with this name or fingerprint already exists"),
		}},
	})
}

func TestUnitKeyTypeOf(t *testing.T) {
	for key, want := range map[string]string{
		"ssh-ed25519 AAAA x":                 "ED25519",
		"sk-ssh-ed25519@openssh.com AAAA x":  "ED25519",
		"ecdsa-sha2-nistp256 AAAA x":         "ECDSA",
		"ssh-rsa AAAA x":                     "RSA",
		"  ssh-ed25519   AAAA  with spaces ": "ED25519",
	} {
		if got := keyTypeOf(key); got != want {
			t.Errorf("keyTypeOf(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestUnitProviderNeedsKey(t *testing.T) {
	t.Setenv(EnvAPIKey, "")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      `data "runcrate_storage_regions" "all" {}`,
			ExpectError: regexp.MustCompile(`Missing Runcrate API key`),
		}},
	})
}

func TestUnitProviderSessionTokenNeedsProject(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
provider "runcrate" {
  api_key = "eyJhbGciOi.session.token"
}
data "runcrate_storage_regions" "all" {}
`,
			ExpectError: regexp.MustCompile(`Missing workspace ID`),
		}},
	})
}

func TestUnitProviderUnauthorized(t *testing.T) {
	f := newFakeAPI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
provider "runcrate" {
  api_key  = "rc_live_wrong"
  base_url = "` + f.srv.URL + `/api/v1"
}
data "runcrate_storage_regions" "all" {}
`,
			ExpectError: errRe("401 (unauthorized): Invalid or revoked API key"),
		}},
	})
}
