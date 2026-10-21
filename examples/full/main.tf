# A GPU machine with SSH access, a firewall rule and an HTTPS link, in the
# environment the API key belongs to.
#
#   export RUNCRATE_API_KEY=rc_live_...
#   terraform init && terraform apply

terraform {
  required_providers {
    runcrate = {
      source  = "runcrateai/runcrate"
      version = "~> 0.1"
    }
  }
}

provider "runcrate" {}

variable "gpu_type" {
  description = "The GPU model to launch, such as A4000, L40S or H100."
  type        = string
  default     = "A4000"
}

variable "office_cidr" {
  description = "The network allowed to reach the metrics port."
  type        = string
  default     = "203.0.113.0/24"
}

data "runcrate_environment" "current" {}

# Live options for that GPU, lowest price per hour first.
data "runcrate_instance_types" "gpu" {
  gpu_type = var.gpu_type
}

resource "runcrate_ssh_key" "me" {
  name       = "me"
  public_key = file("~/.ssh/id_ed25519.pub")
}

# Prometheus metrics on 9100, from the office only.
resource "runcrate_firewall_rule" "metrics" {
  protocol    = "tcp"
  port_from   = 9100
  sources     = [var.office_cidr]
  description = "node exporter from the office"
}

resource "runcrate_instance" "app" {
  name                = "app"
  instance_type_id    = data.runcrate_instance_types.gpu.instance_types[0].id
  ssh_key_id          = runcrate_ssh_key.me.id
  max_runtime_minutes = 120

  # Any web app listening on 8080 works; this one serves a directory listing.
  startup_commands = ["nohup python3 -m http.server 8080 >/var/log/app.log 2>&1 &"]
}

# The app on port 8080, over HTTPS, for members of the workspace.
resource "runcrate_instance_link" "app" {
  instance_id = runcrate_instance.app.id
  port        = 8080
}

output "environment" {
  value = data.runcrate_environment.current.name
}

output "ip" {
  value = runcrate_instance.app.ip
}

output "url" {
  value = runcrate_instance_link.app.url
}

output "price_per_hour" {
  value = runcrate_instance.app.price_per_hour
}
