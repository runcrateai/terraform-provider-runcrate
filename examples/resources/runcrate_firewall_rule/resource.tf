# Opens TCP 8888 to one office network on every machine of the API key's environment.
resource "runcrate_firewall_rule" "jupyter" {
  protocol    = "tcp"
  port_from   = 8888
  sources     = ["203.0.113.0/24"]
  description = "Jupyter from the office"
}

# A UDP range open to everyone.
resource "runcrate_firewall_rule" "game_server" {
  protocol  = "udp"
  port_from = 27015
  port_to   = 27020
  sources   = ["anywhere"]
}
