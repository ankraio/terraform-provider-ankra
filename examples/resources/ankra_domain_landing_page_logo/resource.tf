resource "ankra_domain_landing_page_logo" "organisation" {
  content_base64 = filebase64("${path.module}/logo.svg")
  content_type   = "image/svg+xml"
}
