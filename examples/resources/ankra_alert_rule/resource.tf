resource "ankra_alert_rule" "node_not_ready" {
  name              = "node-not-ready"
  description       = "A node in any cluster stops being ready"
  destination_names = [ankra_alert_destination.ops.name]

  rules = [{
    name                         = "a node is not ready"
    resource_type                = "cluster"
    all_clusters                 = true
    severity                     = "critical"
    min_failure_duration_minutes = 5
    conditions = [{
      condition_type     = "metric_threshold"
      condition_operator = "gt"
      condition_value    = "nodes_not_ready"
      threshold_value    = 0
    }]
  }]
}
