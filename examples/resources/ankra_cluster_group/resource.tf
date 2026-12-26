# Every cluster whose environment is production, now and later.
resource "ankra_cluster_group" "production" {
  name        = "Production"
  slug        = "production"
  description = "Clusters that serve customers"

  selector = {
    environment = "production"
  }
}

# A group that lists its clusters.
resource "ankra_cluster_group" "data_team" {
  name        = "Data team"
  slug        = "data-team"
  cluster_ids = [ankra_cluster.analytics.cluster_id]
}
