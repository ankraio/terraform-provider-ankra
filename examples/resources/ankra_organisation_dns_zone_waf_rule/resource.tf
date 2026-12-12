# SPARQL queries trip these Core Rule Set rules on the query path; skip only
# them there and keep inspecting everything else.
resource "ankra_organisation_dns_zone_waf_rule" "sparql_queries" {
  zone        = "prod.acme.ankra.cc"
  action      = "skip_rules"
  hostname    = "sparql.prod.acme.ankra.cc"
  path_prefix = "/sparql"
  rule_ids    = [920420, 933160, 942100, 942151]
  description = "SPARQL queries look like SQL injection"
}

# The uptime monitor's health checks are forwarded without inspection.
resource "ankra_organisation_dns_zone_waf_rule" "uptime_monitor" {
  zone        = "prod.acme.ankra.cc"
  action      = "allow"
  path_prefix = "/healthz"
  methods     = ["GET", "HEAD"]
  sources     = ["192.0.2.0/24", "2001:db8:10::/48"]
  description = "Uptime monitor health checks"
}

# Nothing here runs WordPress: refuse its admin paths outright, in every mode.
resource "ankra_organisation_dns_zone_waf_rule" "wordpress_probes" {
  zone        = "prod.acme.ankra.cc"
  action      = "block"
  path_prefix = "/wp-admin"
  description = "WordPress probes"
}
