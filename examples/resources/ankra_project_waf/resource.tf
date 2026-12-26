resource "ankra_project" "shop" {
  name = "Shop"
  slug = "shop"
}

# Every hosted zone of the project without a policy of its own follows this one.
resource "ankra_project_waf" "shop" {
  project_id  = ankra_project.shop.id
  mode        = "block"
  sensitivity = "standard"
}
