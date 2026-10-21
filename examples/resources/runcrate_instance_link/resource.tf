# Serves port 8080 of the machine over HTTPS to members of the workspace.
resource "runcrate_instance_link" "app" {
  instance_id = runcrate_instance.trainer.id
  port        = 8080
}

# Only these addresses can open the notebook.
resource "runcrate_instance_link" "notebook" {
  instance_id = runcrate_instance.trainer.id
  port        = 8888
  access      = "ips"
  sources     = ["203.0.113.0/24"]
}

output "app_url" {
  value = runcrate_instance_link.app.url
}
