resource "ankra_cluster_agent_tolerations" "prod" {
  cluster_id = "0b6f1d2e-1111-4222-8333-944445555666"

  tolerations = [
    { key = "dedicated", value = "infra", effect = "NoSchedule" },
    { key = "gpu", operator = "Exists", effect = "NoSchedule" },
  ]
}
