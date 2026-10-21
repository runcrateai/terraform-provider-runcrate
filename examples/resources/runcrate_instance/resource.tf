# The lowest-priced option with one A100, read live: prices change with supply.
data "runcrate_instance_types" "a100" {
  gpu_type  = "A100"
  gpu_count = 1
}

resource "runcrate_ssh_key" "laptop" {
  name       = "laptop"
  public_key = file("~/.ssh/id_ed25519.pub")
}

resource "runcrate_instance" "trainer" {
  name                = "trainer"
  instance_type_id    = data.runcrate_instance_types.a100.instance_types[0].id
  ssh_key_id          = runcrate_ssh_key.laptop.id
  max_runtime_minutes = 240

  startup_commands = ["nvidia-smi"]

  timeouts {
    create = "15m"
  }
}

output "ip" {
  value = runcrate_instance.trainer.ip
}

output "price_per_hour" {
  value = runcrate_instance.trainer.price_per_hour
}
