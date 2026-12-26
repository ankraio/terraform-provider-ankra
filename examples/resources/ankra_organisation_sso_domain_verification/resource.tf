# Add depends_on for the resource that publishes the TXT record.
resource "ankra_organisation_sso_domain_verification" "example" {
  domain_id = ankra_organisation_sso_domain.example.id
}
