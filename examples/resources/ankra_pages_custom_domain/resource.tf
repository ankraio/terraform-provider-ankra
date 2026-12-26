resource "ankra_pages_custom_domain" "handbook" {
  site_name = "handbook"
  hostname  = "handbook.example.com"
}

# Publish both records where the domain's DNS is hosted. The first proves the
# hostname is yours, the second sends it to the site. This example uses the
# hashicorp/dns provider.
resource "dns_txt_record_set" "ownership" {
  zone = "example.com."
  name = trimsuffix(ankra_pages_custom_domain.handbook.dns_records[0].name, ".example.com")
  txt  = [ankra_pages_custom_domain.handbook.dns_records[0].value]
}

resource "dns_cname_record" "routing" {
  zone  = "example.com."
  name  = trimsuffix(ankra_pages_custom_domain.handbook.dns_records[1].name, ".example.com")
  cname = "${ankra_pages_custom_domain.handbook.dns_records[1].value}."
}
