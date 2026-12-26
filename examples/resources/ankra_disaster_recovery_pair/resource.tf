resource "ankra_disaster_recovery_pair" "shop" {
  primary_cluster_id = ankra_cluster.production.id
  standby_cluster_id = ankra_cluster.standby.id
  stack_name         = "shop"

  # A failover points this record at the standby.
  dns_record_id      = ankra_organisation_dns_record.shop.id
  standby_dns_target = "ingress.standby.example.com"

  health_check_url = "https://shop.example.com/healthz"
}

# The standby is empty until a person runs:
#   ankra backup dr sync <pair_id>
output "disaster_recovery_pair_id" {
  value = ankra_disaster_recovery_pair.shop.id
}
