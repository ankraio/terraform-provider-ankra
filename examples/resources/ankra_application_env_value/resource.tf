# The default every environment shares.
resource "ankra_application_env_value" "log_level" {
  application_id = "0a1b2c3d-1111-4222-8333-944445555666"
  key            = "LOG_LEVEL"
  value          = "info"
}

# One environment's own value.
resource "ankra_application_env_value" "staging_log_level" {
  application_id = "0a1b2c3d-1111-4222-8333-944445555666"
  environment_id = "5e6f7a8b-1111-4222-8333-944445555777"
  key            = "LOG_LEVEL"
  value          = "debug"
}
