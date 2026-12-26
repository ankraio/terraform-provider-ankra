# The organisation closes a ticket once its alert has been quiet for half an hour.
resource "ankra_alert_stop_setting" "organisation" {
  on_stop       = "close"
  quiet_minutes = 30
}

# In production a person looks at every ticket.
resource "ankra_alert_stop_setting" "production" {
  environment = "production"
  on_stop     = "keep_open"
}

# One noisy cluster waits longer.
resource "ankra_alert_stop_setting" "load_test" {
  cluster_id    = "0b6f1d2e-1111-4222-8333-944445555666"
  on_stop       = "close"
  quiet_minutes = 240
}
