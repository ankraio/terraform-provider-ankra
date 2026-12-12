data "ankra_registry_images" "api" {
  repository = "storefront/api"
  max_images = 20
}

output "newest_api_image" {
  value = try("${data.ankra_registry_images.api.path}@${data.ankra_registry_images.api.images[0].digest}", null)
}

# Images whose vulnerabilities are unknown: never scanned, or scanned without counts.
output "api_images_without_scan_counts" {
  value = [for image in data.ankra_registry_images.api.images : image.digest if try(image.scan.total, null) == null]
}
