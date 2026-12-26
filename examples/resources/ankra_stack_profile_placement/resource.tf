# One production cluster per zone, three at most.
resource "ankra_stack_profile_placement" "monitoring" {
  profile_id   = ankra_stack_profile.monitoring.id
  selector     = { environment = "production", team = "shop" }
  max_clusters = 3
  spread_by    = "zone"

  parameters = {
    retention = "15d"
  }
}
