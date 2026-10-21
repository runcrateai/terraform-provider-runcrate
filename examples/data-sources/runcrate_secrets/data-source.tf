# Secret values are set in the dashboard and every launch in the environment gets them.
# Terraform only sees their names.
data "runcrate_secrets" "env" {}

check "hf_token_is_set" {
  assert {
    condition     = contains(data.runcrate_secrets.env.names, "HF_TOKEN")
    error_message = "Set HF_TOKEN in the dashboard before launching the model server."
  }
}
