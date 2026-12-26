data "ankra_disaster_recovery_pair" "shop" {
  primary_cluster_id = ankra_cluster.production.id
  stack_name         = "shop"
}

output "shop_failover" {
  value = {
    ready    = data.ankra_disaster_recovery_pair.shop.is_failover_ready
    blockers = data.ankra_disaster_recovery_pair.shop.failover_blockers
  }
}
