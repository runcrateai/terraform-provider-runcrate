terraform {
  required_providers {
    runcrate = {
      source  = "runcrateai/runcrate"
      version = "~> 0.1"
    }
  }
}

# The API key comes from RUNCRATE_API_KEY. It belongs to one environment,
# and everything below is created there.
provider "runcrate" {}
