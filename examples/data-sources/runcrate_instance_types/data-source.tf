# Every option you can launch now, lowest price per hour first.
data "runcrate_instance_types" "all" {}

# Only H100s.
data "runcrate_instance_types" "h100" {
  gpu_type = "H100"
}

locals {
  # The lowest-priced option that has a GPU.
  lowest_priced_gpu = [for t in data.runcrate_instance_types.all.instance_types : t if t.gpu_count > 0][0]
}

output "gpu" {
  value = "${local.lowest_priced_gpu.gpu_type} in ${local.lowest_priced_gpu.region} at $${local.lowest_priced_gpu.price_per_hour}/h"
}
