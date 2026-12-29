resource "ankra_tunnel" "production" {
  name = "production"

  # Each hostname with the URL its requests go to, as the connector reaches it.
  hostnames = {
    "app.example.com" = "http://web:8080"
    "api.example.com" = "http://api:8080"
  }

  # Change the value to replace the token in place.
  rotation_triggers = {
    rotated = "2026-12"
  }
}

# What the connector runs with, next to the service.
output "connector_environment" {
  value = {
    ANKRA_TUNNEL_RELAY = ankra_tunnel.production.relay_address
    ANKRA_TUNNEL_TOKEN = ankra_tunnel.production.token
  }
  sensitive = true
}
