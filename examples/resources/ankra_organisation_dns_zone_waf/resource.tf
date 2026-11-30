data "ankra_organisation_dns_zone" "this" {}

# Watch what the edge WAF would refuse across the organisation zone and every
# cluster zone below it before blocking.
resource "ankra_organisation_dns_zone_waf" "organisation" {
  zone = data.ankra_organisation_dns_zone.this.fqdn
  mode = "monitor"
}

# The production cluster zone blocks, at the stricter paranoia level.
resource "ankra_organisation_dns_zone_waf" "production" {
  zone        = "prod.${data.ankra_organisation_dns_zone.this.fqdn}"
  mode        = "block"
  sensitivity = "strict"
}
