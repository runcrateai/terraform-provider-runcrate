data "runcrate_templates" "model_runners" {
  category = "Model Runners"
}

output "templates" {
  value = { for t in data.runcrate_templates.model_runners.templates : t.name => t.id }
}
