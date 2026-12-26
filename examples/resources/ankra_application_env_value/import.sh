# A shared default is imported by <application_id>/<key>.
terraform import ankra_application_env_value.log_level 0a1b2c3d-1111-4222-8333-944445555666/LOG_LEVEL

# An environment's own value is imported by <application_id>/<environment_id>/<key>.
terraform import ankra_application_env_value.staging_log_level 0a1b2c3d-1111-4222-8333-944445555666/5e6f7a8b-1111-4222-8333-944445555777/LOG_LEVEL
