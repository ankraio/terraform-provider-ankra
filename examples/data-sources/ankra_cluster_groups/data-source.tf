data "ankra_cluster_groups" "all" {}

output "cluster_group_ids" {
  value = { for group in data.ankra_cluster_groups.all.groups : group.slug => group.id }
}
