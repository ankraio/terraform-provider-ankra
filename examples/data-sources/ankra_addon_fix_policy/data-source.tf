# The setting in force for the organisation.
data "ankra_addon_fix_policy" "organisation" {}

# The level one cluster's add-ons get, and every hold that covers it.
data "ankra_addon_fix_policy" "payments" {
  cluster_id = "3f2b1a90-0c4d-4e5f-8a7b-1c2d3e4f5a6b"
}

output "payments_add_on_fixes" {
  value = {
    level = data.ankra_addon_fix_policy.payments.cluster.level
    rule  = data.ankra_addon_fix_policy.payments.cluster.rule
    held  = [for hold in data.ankra_addon_fix_policy.payments.holds : hold.chart_name]
  }
}
