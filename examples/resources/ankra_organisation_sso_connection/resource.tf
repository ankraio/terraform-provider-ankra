# On Terraform 1.11 or later the secret never reaches plan or state.
resource "ankra_organisation_sso_connection" "entra" {
  issuer                   = "https://login.microsoftonline.com/${var.entra_tenant_id}/v2.0"
  client_id                = var.entra_client_id
  client_secret_wo         = var.entra_client_secret
  client_secret_wo_version = 1
}
