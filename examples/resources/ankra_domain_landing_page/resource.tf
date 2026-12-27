resource "ankra_domain_landing_page" "organisation" {
  mode      = "custom"
  headline  = "Something new is coming"
  paragraph = "We are building it now. Write to us to hear when it opens."
  accent    = "#1f6feb"

  buttons = [
    { label = "Contact us", url = "https://example.com/contact" },
  ]
}
