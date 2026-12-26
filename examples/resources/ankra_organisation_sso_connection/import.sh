# An organisation has one connection. Its id is `connection_id` of data.ankra_organisation_sso.
# The client secret is not read back: the next apply sends the configured one.
terraform import ankra_organisation_sso_connection.entra 4f0c0000-0000-4000-8000-0000000000dd
