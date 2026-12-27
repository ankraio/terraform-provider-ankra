# Everyone who reaches a project.
resource "ankra_pages_site_grant" "platform_team" {
  site_name  = "handbook"
  project_id = ankra_project.platform.id
}

# One person outside the organisation. This has to be confirmed and always ends.
resource "ankra_pages_site_grant" "auditor" {
  site_name                  = "handbook"
  email                      = "auditor@partner.example"
  allow_outside_organisation = true
  ends_at                    = "2027-02-01T00:00:00Z"
}
