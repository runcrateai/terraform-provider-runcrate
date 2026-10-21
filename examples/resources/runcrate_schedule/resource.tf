# Every weeknight at 02:00 London time, a fine-tuning run on one A4000,
# stopped after three hours whatever happens.
resource "runcrate_schedule" "nightly" {
  name     = "nightly-finetune"
  kind     = "instance"
  cron     = "0 2 * * 1-5"
  timezone = "Europe/London"

  spec = jsonencode({
    name                = "nightly-finetune"
    gpu_type            = "A4000"
    ssh_key_id          = runcrate_ssh_key.laptop.id
    max_runtime_minutes = 180
    startup_commands    = ["cd /workspace && ./train.sh"]
  })
}

# Once, paused until you turn it on.
resource "runcrate_schedule" "benchmark" {
  kind    = "instance"
  run_at  = "2026-12-01T09:00:00Z"
  enabled = false

  spec = jsonencode({
    name                = "benchmark"
    gpu_type            = "H100"
    max_runtime_minutes = 60
  })
}
