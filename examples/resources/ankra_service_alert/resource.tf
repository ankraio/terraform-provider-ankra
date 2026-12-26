resource "ankra_service_alert" "orders_disk" {
  instance_id = "5c1f7a3e-2b4d-4c6e-8f90-1a2b3c4d5e6f"
  name        = "Orders database disk"
  severity    = "critical"

  condition = {
    signal            = "disk_above"
    threshold_percent = 85
    hold_minutes      = 10
  }

  send_to = [ankra_alert_destination.operations.id]
}
