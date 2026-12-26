resource "ankra_organisation_sso_domain" "example" {
  domain     = "example.com"
  depends_on = [ankra_organisation_sso_connection.entra]
}

output "sso_txt_record" {
  value = {
    name  = ankra_organisation_sso_domain.example.verification_record_name
    value = ankra_organisation_sso_domain.example.verification_record_value
  }
}
