// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestAccDNSDomainsDataSource(t *testing.T) {
	fake := newRouteFake(t)
	clusterID := "0b6f1d2e-1111-4222-8333-944445555666"
	fake.handle("GET /api/v1/org/dns/domains", func(writer http.ResponseWriter, request *http.Request) {
		clusterZone := map[string]any{"name": "prod.acme.ankra.cc", "provider": "ankra_cloud", "scope": "cluster", "cluster_id": clusterID, "cluster_name": "prod",
			"credential_name": nil, "zone_id": "zone-prod", "state": "active", "record_access": "read_write", "external_dns": true}
		cloudflareZone := map[string]any{"name": "acme.example", "provider": "cloudflare", "scope": "organisation", "cluster_id": nil, "cluster_name": nil,
			"credential_name": "cloudflare-main", "zone_id": "023e105f4ecef8ad9ca31a8372d0c353", "state": "active", "record_access": "read_write", "external_dns": false}
		query := request.URL.Query()
		switch {
		case query.Get("cluster_id") == clusterID:
			writeJSON(t, writer, http.StatusOK, map[string]any{"items": []any{clusterZone}, "errors": []any{}})
		case query.Get("cluster_id") != "":
			writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "Cluster not found"})
		case query.Get("provider") == "avura":
			writeJSON(t, writer, http.StatusOK, map[string]any{"items": []any{}, "errors": []any{}})
		default:
			writeJSON(t, writer, http.StatusOK, map[string]any{"items": []any{clusterZone, cloudflareZone},
				"errors": []any{map[string]any{"provider": "avura", "detail": "the provider did not answer"}}})
		}
	})
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fake.providerBlock() + `
data "ankra_dns_domains" "unknown" {
  cluster_id = "00000000-0000-4000-8000-000000000000"
}
`,
				ExpectError: regexp.MustCompile(`Cluster not found`),
			},
			{
				Config: fake.providerBlock() + `
data "ankra_dns_domains" "unknown" {
  dns_provider = "route53"
}
`,
				ExpectError: regexp.MustCompile(`cloudflare`),
			},
			{
				Config: fake.providerBlock() + `
data "ankra_dns_domains" "all" {}

data "ankra_dns_domains" "cluster" {
  cluster_id = "` + clusterID + `"
}

data "ankra_dns_domains" "avura" {
  dns_provider = "avura"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.ankra_dns_domains.all", "domains.#", "2"),
					resource.TestCheckResourceAttr("data.ankra_dns_domains.all", "domains.0.cluster_name", "prod"),
					resource.TestCheckResourceAttr("data.ankra_dns_domains.all", "domains.0.external_dns", "true"),
					resource.TestCheckResourceAttr("data.ankra_dns_domains.all", "domains.1.credential_name", "cloudflare-main"),
					resource.TestCheckNoResourceAttr("data.ankra_dns_domains.all", "domains.1.cluster_id"),
					resource.TestCheckResourceAttr("data.ankra_dns_domains.all", "errors.0.provider", "avura"),
					resource.TestCheckResourceAttr("data.ankra_dns_domains.cluster", "domains.#", "1"),
					resource.TestCheckResourceAttr("data.ankra_dns_domains.cluster", "errors.#", "0"),
					resource.TestCheckResourceAttr("data.ankra_dns_domains.avura", "domains.#", "0"),
				),
			},
		},
	})
}
