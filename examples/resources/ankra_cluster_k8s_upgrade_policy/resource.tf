resource "ankra_cluster_k8s_upgrade_policy" "prod" {
  cluster_id               = "0b6f1d2e-1111-4222-8333-944445555666"
  window_days              = ["sat", "sun"]
  window_start_hour_utc    = 1
  window_duration_hours    = 6
  automatic_patch_upgrades = true
}
