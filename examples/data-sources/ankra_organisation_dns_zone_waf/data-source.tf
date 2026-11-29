data "ankra_organisation_dns_zone_waf" "production" {
  zone = "prod.acme.ankra.cc"
}

output "production_waf" {
  value = {
    mode        = data.ankra_organisation_dns_zone_waf.production.effective_mode
    sensitivity = data.ankra_organisation_dns_zone_waf.production.effective_sensitivity
    set_at      = coalesce(data.ankra_organisation_dns_zone_waf.production.effective_source_zone, "the default")
  }
}
