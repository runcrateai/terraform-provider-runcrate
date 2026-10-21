# The environment the API key belongs to, where everything this provider manages lands.
data "runcrate_environment" "current" {}

output "environment" {
  value = data.runcrate_environment.current.name
}

output "spent_this_month_usd" {
  value = data.runcrate_environment.current.month_to_date_usd
}
