resource "ankra_pages_site_networks" "handbook" {
  site_name        = "handbook"
  allowed_networks = ["203.0.113.0/24"]
}
