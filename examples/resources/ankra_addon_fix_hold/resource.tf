# Never upgrade cert-manager automatically, anywhere in the organisation.
# The platform keeps the reason given when the hold is created.
resource "ankra_addon_fix_hold" "cert_manager" {
  chart_name     = "cert-manager"
  reason         = "Pinned until the issuer migration is done"
  removal_reason = "The issuer migration is done"
}

# Never upgrade redis automatically on one cluster.
resource "ankra_addon_fix_hold" "sessions_redis" {
  chart_name     = "redis"
  cluster_id     = "3f2b1a90-0c4d-4e5f-8a7b-1c2d3e4f5a6b"
  removal_reason = "Sessions moved to the managed cache"
}
