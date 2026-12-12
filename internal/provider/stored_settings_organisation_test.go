// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// organisationAdoptionSteps refuses a configuration that differs from what
// the organisation stores, then adopts one that matches; neither may write.
func organisationAdoptionSteps(t *testing.T, differing, refusal, matching string, writes func() int) []resource.TestStep {
	noWrites := func() error {
		if count := writes(); count != 0 {
			return fmt.Errorf("a create over stored settings wrote %d times", count)
		}
		return nil
	}
	return []resource.TestStep{
		{Config: differing, ExpectError: regexp.MustCompile(`(?s)Stored settings differ from the configuration.*` + refusal + `.*terraform\s+import`)},
		{
			PreConfig: func() {
				if failure := noWrites(); failure != nil {
					t.Error(failure)
				}
			},
			Config: matching,
			Check:  func(_ *terraform.State) error { return noWrites() },
		},
	}
}

func TestAccOrganisationSettingsAdoptOrRefuseOnCreate(t *testing.T) {
	t.Run("ticket desk settings", func(t *testing.T) {
		fake := newAITicketFake(t)
		config := func(mode string) string {
			return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_ai_ticket_settings" "desk" {
  notify_mode          = %q
  require_agent_review = false
}
`, mode)
		}
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: organisationAdoptionSteps(t, config("mentions"), `notify_mode: "all" -> "mentions"`, config("all"),
				func() int { return len(fake.settingsPuts) }),
		})
	})
	t.Run("project channels", func(t *testing.T) {
		fake := newAITicketFake(t)
		fake.projectChannels = map[string]any{"project_id": aiTicketFakeProjectID, "slack_channel_id": "C0111", "teams_conversation_id": nil}
		writes := 0
		config := func(channel string) string {
			return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_ai_ticket_project_channels" "web" {
  project_id       = %q
  slack_channel_id = %q
}
`, aiTicketFakeProjectID, channel)
		}
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: organisationAdoptionSteps(t, config("C0222"), `slack_channel_id: "C0111" -> "C0222"`, config("C0111"),
				func() int {
					if fake.projectChannels["slack_channel_id"] != "C0111" {
						writes++
					}
					return writes
				}),
		})
	})
	t.Run("pipeline policy", func(t *testing.T) {
		fake := newOrganisationPolicyFake(t)
		config := func(tiers string) string {
			return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_pipeline_policy" "ceiling" {
  allowed_network_tiers = %s
  max_cpu               = "4"
}
`, tiers)
		}
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: organisationAdoptionSteps(t, config(`["egress-https", "egress-all"]`), `allowed_network_tiers: \["egress-https"\] ->`,
				config(`["egress-https"]`), func() int { return len(fake.pipelinePuts) }),
		})
	})
	t.Run("provenance policy", func(t *testing.T) {
		fake := newOrganisationPolicyFake(t)
		fake.provenanceMode = "enforce"
		config := func(mode string) string {
			return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_provenance_policy" "default" {
  mode = %q
}
`, mode)
		}
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: organisationAdoptionSteps(t, config("off"), `mode: "enforce" -> "off"`, config("enforce"),
				func() int {
					if fake.provenanceMode != "enforce" {
						return 1
					}
					return 0
				}),
		})
	})
}
