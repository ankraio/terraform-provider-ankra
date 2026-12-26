data "ankra_organisation_sso" "current" {}

output "register_this_redirect_uri" {
  value = data.ankra_organisation_sso.current.redirect_uri
}
