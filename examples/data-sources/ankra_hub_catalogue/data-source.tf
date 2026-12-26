data "ankra_hub_catalogue" "all" {}

output "ankra_stack_profiles" {
  value = {
    for profile in data.ankra_hub_catalogue.all.stack_profiles : profile.name => profile.id
    if profile.publisher_is_ankra
  }
}
