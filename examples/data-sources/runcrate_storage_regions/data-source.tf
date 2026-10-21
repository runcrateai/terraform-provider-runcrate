data "runcrate_storage_regions" "all" {}

output "regions" {
  value = data.runcrate_storage_regions.all.regions[*].name
}
