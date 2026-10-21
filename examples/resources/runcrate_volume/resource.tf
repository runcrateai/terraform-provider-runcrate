data "runcrate_storage_regions" "all" {}

resource "runcrate_volume" "datasets" {
  name    = "datasets"
  size_gb = 100
  region  = data.runcrate_storage_regions.all.regions[0].name
}
