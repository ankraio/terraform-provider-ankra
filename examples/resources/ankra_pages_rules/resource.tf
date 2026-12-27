resource "ankra_pages_rules" "organisation" {
  public_by          = "admins"
  guests_by          = "admins"
  guest_domains      = ["partner.example"]
  guest_longest_days = 30
}
