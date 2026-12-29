data "ankra_tunnel" "production" {
  name = "production"
}

output "production_is_connected" {
  value = data.ankra_tunnel.production.status == "connected"
}
