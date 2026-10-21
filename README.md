# Terraform provider for Runcrate

Launch GPU machines on [Runcrate](https://www.runcrate.ai/?utm_source=terraform&utm_medium=directory&utm_campaign=gpu_pricing)
from Terraform or OpenTofu, with the SSH keys, HTTPS links, firewall rules, volumes and schedules that go with them.

- Registry address: `aeonmindai/runcrate` ([Terraform Registry](https://registry.terraform.io/providers/aeonmindai/runcrate), [OpenTofu Registry](https://search.opentofu.org/provider/aeonmindai/runcrate))
- Documentation: [`docs/`](docs/index.md), also on both registries

## What it manages

| Resources | |
| --- | --- |
| `runcrate_instance` | A machine. Waits until it runs, and reports its IP and live price per hour. |
| `runcrate_instance_link` | An HTTPS link to a port of a machine, for the workspace, the public or a list of addresses. |
| `runcrate_ssh_key` | An SSH public key to log in with. |
| `runcrate_firewall_rule` | A port or range opened on the machines of the environment. |
| `runcrate_volume` | A storage volume that outlives machines. |
| `runcrate_schedule` | Starts a machine or a job later, once or on a cron. |

| Data sources | |
| --- | --- |
| `runcrate_instance_types` | Every option you can launch now, with its GPU, region and live price per hour. |
| `runcrate_templates` | Launch templates: an image and startup commands ready to go. |
| `runcrate_storage_regions` | The regions a volume can be created in. |
| `runcrate_environment` | The environment the API key belongs to, with its budget and spend. |
| `runcrate_secrets` | The names of the secrets set in that environment. |

Every resource can be imported.

## Install

```hcl
terraform {
  required_providers {
    runcrate = {
      source  = "aeonmindai/runcrate"
      version = "~> 0.1"
    }
  }
}

provider "runcrate" {}
```

The same block works in OpenTofu.

## Quick start

1. Create an API key in the [dashboard](https://www.runcrate.ai/dashboard/api-keys?utm_source=terraform&utm_medium=directory&utm_campaign=gpu_pricing)
   and export it:

   ```shell
   export RUNCRATE_API_KEY=rc_live_...
   ```

2. Save this as `main.tf`:

   ```hcl
   terraform {
     required_providers {
       runcrate = { source = "aeonmindai/runcrate" }
     }
   }

   provider "runcrate" {}

   # Live options for one GPU model, lowest price per hour first.
   data "runcrate_instance_types" "a4000" {
     gpu_type = "A4000"
   }

   resource "runcrate_ssh_key" "me" {
     name       = "me"
     public_key = file("~/.ssh/id_ed25519.pub")
   }

   resource "runcrate_instance" "box" {
     name                = "box"
     instance_type_id    = data.runcrate_instance_types.a4000.instance_types[0].id
     ssh_key_id          = runcrate_ssh_key.me.id
     max_runtime_minutes = 60
   }

   resource "runcrate_instance_link" "app" {
     instance_id = runcrate_instance.box.id
     port        = 8080
   }

   output "ip" {
     value = runcrate_instance.box.ip
   }

   output "url" {
     value = runcrate_instance_link.app.url
   }

   output "price_per_hour" {
     value = runcrate_instance.box.price_per_hour
   }
   ```

3. `terraform init && terraform apply`. The machine is billed per hour from launch until `terraform destroy`, or until
   `max_runtime_minutes` stops it.

A fuller example, with a firewall rule, is in [`examples/full`](examples/full/main.tf).

## Environments, budgets and secrets

An API key manages one environment: everything the provider creates lands in the environment the key belongs to and is
billed to its budget. Create environments, set budgets and make keys for them in the dashboard; to manage several
environments from one configuration, give each its own provider alias and key.

Secret values are set in the dashboard, and every machine launched in the environment gets them as environment
variables. They never reach Terraform or its state. `runcrate_secrets` lists their names.

## Prices

Prices change with supply. Read them from `runcrate_instance_types` (`price_per_hour`, lowest first) instead of
hard-coding them; `runcrate_instance` also reports the `price_per_hour` of the machine it launched. See
[GPU pricing](https://www.runcrate.ai/pricing?utm_source=terraform&utm_medium=directory&utm_campaign=gpu_pricing).

## Provider arguments

| Argument | Environment variable | |
| --- | --- | --- |
| `api_key` | `RUNCRATE_API_KEY` | A Runcrate API key, `rc_live_...`. Sensitive. |
| `base_url` | `RUNCRATE_BASE_URL` | The API root, `https://www.runcrate.ai/api/v1` by default. |

The provider retries rate limits and server errors as the Runcrate SDKs do: up to 3 retries with exponential backoff,
honouring `Retry-After` up to 60 seconds. A launch the API refuses (`launch_refused`) is never retried, and a launch is
never retried after a timeout, since it may have gone through.

## Development

Requirements: Go 1.25 or later, and Terraform or OpenTofu for the tests.

```shell
make build      # go build ./...
make test       # unit tests against an in-memory fake of the API
make lint       # golangci-lint
make generate   # format examples/ and regenerate docs/
```

Acceptance tests run against the live API and create real resources:

```shell
export RUNCRATE_API_KEY=rc_live_...
make testacc                                  # SSH keys, firewall rules, schedules, data sources
RUNCRATE_ACC_INSTANCE=1 make testacc          # also launches one machine on the lowest-priced GPU
```

To try a local build, point Terraform at it with `dev_overrides`:

```hcl
# ~/.terraformrc
provider_installation {
  dev_overrides {
    "aeonmindai/runcrate" = "/path/to/go/bin"
  }
  direct {}
}
```

Releases: see [RELEASING.md](RELEASING.md).

## License

[MPL-2.0](LICENSE)
