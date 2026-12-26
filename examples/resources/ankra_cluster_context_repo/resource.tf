resource "ankra_cluster_context_repo" "prod" {
  cluster_id = "0b6f1d2e-1111-4222-8333-944445555666"
  owner      = "acme"
  repository = "shop-infrastructure"
  branch     = "main"
  note       = "The charts and values this cluster runs."
}
