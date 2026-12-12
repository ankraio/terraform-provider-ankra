# The staging copy of the shop is only monitored, whatever its zone does.
resource "ankra_organisation_dns_zone_waf_hostname" "shop_staging" {
  zone     = "prod.acme.ankra.cc"
  hostname = "shop-staging.prod.acme.ankra.cc"
  mode     = "monitor"
}
