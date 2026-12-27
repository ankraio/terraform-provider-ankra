// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func unknownBaseURLProvider(address string) string {
	return fmt.Sprintf(`
resource "terraform_data" "platform" {
  input = %q
}

provider "ankra" {
  token    = "test-token"
  base_url = terraform_data.platform.output
}
`, address)
}

// TestAccUnknownBaseURLSendsNothing plans a data source while base_url is
// known only after apply: no address gets a request, the one in the
// environment included.
func TestAccUnknownBaseURLSendsNothing(t *testing.T) {
	platform, environment := newRouteFake(t), newRouteFake(t)
	t.Setenv(baseURLEnvironmentVariable, environment.server.URL)
	for name, body := range map[string]string{
		"a data source with the shared client": `data "ankra_mcp_servers" "all" {}`,
		"a data source with its own token":     `data "ankra_clusters" "all" { ankra_token = "other-token" }`,
	} {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      unknownBaseURLProvider(platform.server.URL) + body,
					ExpectError: regexp.MustCompile(`base_url is\s+not\s+known`),
				}},
			})
		})
	}
	if served := append(platform.served(), environment.served()...); len(served) != 0 {
		t.Errorf("sent %v while base_url was not known", served)
	}
}

// TestAccBaseURLKnownAtApply creates a resource whose base_url becomes known
// during the apply: every request goes to that address.
func TestAccBaseURLKnownAtApply(t *testing.T) {
	platform, environment := newMCPFake(t), newRouteFake(t)
	t.Setenv(baseURLEnvironmentVariable, environment.server.URL)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: unknownBaseURLProvider(platform.server.URL) + `
resource "ankra_mcp_server" "test" {
  name      = "sentry"
  transport = "http"
  url       = "https://mcp.example.com/mcp"
}
`,
			Check: resource.TestCheckResourceAttrSet("ankra_mcp_server.test", "id"),
		}},
	})
	if served := environment.served(); len(served) != 0 {
		t.Errorf("sent %v to the address in the environment", served)
	}
}
