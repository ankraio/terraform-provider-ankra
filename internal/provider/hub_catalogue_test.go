// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestAccHubCatalogueDataSource(t *testing.T) {
	fake := newRouteFake(t)
	isOff := true
	fake.handle("GET /api/v1/hub/catalogue", func(writer http.ResponseWriter, _ *http.Request) {
		if isOff {
			writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "Not Found"})
			return
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{
			"generated_at": "2026-12-26T10:00:00Z",
			"addons": []any{map[string]any{"kind": "addon", "name": "cert-manager", "display_name": "cert-manager", "description": nil,
				"category": "security", "icon_url": nil, "website_url": nil, "documentation_url": nil}},
			"stack_profiles": []any{map[string]any{"kind": "stack_profile", "id": placementProfileID, "name": "Web shop", "description": "A shop",
				"category": "application", "tags": []any{"web"}, "logo_url": nil, "current_version": 4, "publisher_name": "Ankra", "publisher_slug": "ankra",
				"publisher_is_ankra": true, "publisher_verified": true, "updated_at": "2026-12-01T10:00:00Z"}},
			"mcp_servers": []any{},
		})
	})
	const address = "data.ankra_hub_catalogue.test"
	config := fake.providerBlock() + `data "ankra_hub_catalogue" "test" {}`
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, ExpectError: regexp.MustCompile("Ankra Hub is not switched on")},
			{PreConfig: func() { isOff = false }, Config: config, Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(address, "addons.0.name", "cert-manager"),
				resource.TestCheckNoResourceAttr(address, "addons.0.description"),
				resource.TestCheckResourceAttr(address, "stack_profiles.0.id", placementProfileID),
				resource.TestCheckResourceAttr(address, "stack_profiles.0.current_version", "4"),
				resource.TestCheckResourceAttr(address, "stack_profiles.0.tags.0", "web"),
				resource.TestCheckResourceAttr(address, "mcp_servers.#", "0"),
			)},
		},
	})
}
