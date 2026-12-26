# Arrange an Overview on the page, import it, and keep the document in a file.
resource "ankra_application_overview_layout" "shop" {
  application_id = "0a1b2c3d-1111-4222-8333-944445555666"
  content        = file("${path.module}/overview-layout.json")
}
