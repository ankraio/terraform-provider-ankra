data "ankra_dns_domains" "all" {}

# The zones Ankra can write records in, by provider.
output "writable_zones" {
  value = {
    for domain in data.ankra_dns_domains.all.domains : domain.name => domain.provider...
    if domain.record_access == "read_write"
  }
}

data "ankra_dns_domains" "production" {
  cluster_id = "0b6f1d2e-1111-4222-8333-944445555666"
}
