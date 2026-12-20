# The payments cluster keeps add-on fixes to the fix card, whatever the
# organisation's production level says.
resource "ankra_addon_fix_cluster_override" "payments" {
  cluster_id     = "3f2b1a90-0c4d-4e5f-8a7b-1c2d3e4f5a6b"
  level          = "you_run_it"
  reason         = "Card processing changes go through the change board"
  removal_reason = "Payments follows the organisation's production level again"
}
