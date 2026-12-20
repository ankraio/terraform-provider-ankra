# Ankra is to upgrade add-ons on its own on non-production clusters, inside
# a weekend window; today it runs as a trial that records what it would have
# done and changes nothing. Production keeps a person in the loop. Fields
# left out (here the severity floor) keep whatever is stored.
resource "ankra_addon_fix_policy" "fixes" {
  production_level     = "together"
  non_production_level = "ankra_runs_it"

  # Raising a column to ankra_runs_it is the organisation's consent: an
  # owner or admin applies it, with one line for the audit log.
  reason = "Staging has taken every add-on fix for a month without a rollback"

  maintenance_window = {
    days           = ["sat", "sun"]
    start_hour_utc = 2
    duration_hours = 6
  }

  production_rehearsal_hours       = 72
  max_upgrades_per_cluster_per_day = 2
}
