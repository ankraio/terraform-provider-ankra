# The goals Security > Dashboard measures time to fix against.
resource "ankra_security_settings" "goals" {
  critical_fix_days = 14
  high_fix_days     = 60
}
