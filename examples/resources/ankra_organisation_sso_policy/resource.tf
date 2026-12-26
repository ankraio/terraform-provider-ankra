# Sign in through sign_in_url once before setting enforcement = "required".
resource "ankra_organisation_sso_policy" "organisation" {
  is_enabled           = true
  enforcement          = "optional"
  break_glass_user_ids = [var.break_glass_user_id]

  depends_on = [ankra_organisation_sso_domain_verification.example]
}
