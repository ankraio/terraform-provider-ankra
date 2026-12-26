# Nothing in the project runs WordPress: refuse its admin paths in every mode.
resource "ankra_project_waf_rule" "wordpress_probes" {
  project_id  = ankra_project.shop.id
  action      = "block"
  path_prefix = "/wp-admin"
  description = "WordPress probes"
}

# The search page trips one Core Rule Set rule; skip only that one, only there.
resource "ankra_project_waf_rule" "search" {
  project_id  = ankra_project.shop.id
  action      = "skip_rules"
  path_prefix = "/search"
  rule_ids    = [942100]
  description = "Search queries look like SQL injection"
}
