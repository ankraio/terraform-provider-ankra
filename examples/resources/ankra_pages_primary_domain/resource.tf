resource "ankra_pages_primary_domain" "handbook" {
  site_name = "handbook"
  hostname  = ankra_pages_custom_domain.handbook.hostname
}
