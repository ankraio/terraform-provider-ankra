resource "ankra_organisation_sso_group_mappings" "organisation" {
  roles = {
    "platform-admins" = "admin"
    "engineering"     = "member"
    "auditors"        = "read-only"
  }

  depends_on = [ankra_organisation_sso_connection.entra]
}
