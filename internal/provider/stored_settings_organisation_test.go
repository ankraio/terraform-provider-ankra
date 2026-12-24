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
				func() int { return fake.channelPuts }),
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
				func() int { return fake.provenancePuts }),
		})
	})
}

func TestAccPipelinePolicyNeverSavedIsWritten(t *testing.T) {
	fake := newOrganisationPolicyFake(t)
	fake.pipelinePolicy["updated_at"] = nil
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + `
resource "ankra_pipeline_policy" "ceiling" {
  max_cpu = "6"
}
`,
			Check: func(_ *terraform.State) error {
				if len(fake.pipelinePuts) != 1 || fake.pipelinePuts[0]["max_cpu"] != "6" {
					return fmt.Errorf("a policy never saved must be written as configured, wrote %v", fake.pipelinePuts)
				}
				return nil
			},
		}},
	})
}

// testOrganisationConcurrentChange applies first, changes what the platform
// stores after the last refresh, and expects second to be refused without a
// write. The plan does not refresh, so the change is one it never saw.
func testOrganisationConcurrentChange(t *testing.T, first, second, refusal string, change func(), writes func() int) {
	var before int
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: first},
			{
				PreConfig: func() {
					before = writes()
					change()
				},
				Config:      second,
				ExpectError: regexp.MustCompile(`(?s)Stored settings changed since the last refresh.*` + refusal),
			},
			{
				PreConfig: func() {
					if after := writes(); after != before {
						t.Errorf("a refused update wrote %d times", after-before)
					}
				},
				Config: first,
			},
		},
	})
}

func TestAccOrganisationSettingsRefuseAChangeSinceTheLastRefresh(t *testing.T) {
	t.Run("ticket desk settings", func(t *testing.T) {
		fake := newAITicketFake(t)
		config := func(mode string) string {
			return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_ai_ticket_settings" "desk" {
  notify_mode = %q
}
`, mode)
		}
		testOrganisationConcurrentChange(t, config("all"), config("mentions"), `notify_mode: "none" -> "all"`,
			func() { fake.settings["notify_mode"] = "none" }, func() int { return len(fake.settingsPuts) })
	})
	t.Run("project channels", func(t *testing.T) {
		fake := newAITicketFake(t)
		config := func(channel string) string {
			return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_ai_ticket_project_channels" "web" {
  project_id       = %q
  slack_channel_id = %q
}
`, aiTicketFakeProjectID, channel)
		}
		testOrganisationConcurrentChange(t, config("C0111"), config("C0222"), `slack_channel_id: "C0999" -> "C0111"`,
			func() { fake.projectChannels["slack_channel_id"] = "C0999" }, func() int { return fake.channelPuts })
	})
	t.Run("pipeline policy", func(t *testing.T) {
		fake := newOrganisationPolicyFake(t)
		config := func(maxCPU string) string {
			return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_pipeline_policy" "ceiling" {
  max_cpu = %q
}
`, maxCPU)
		}
		testOrganisationConcurrentChange(t, config("4"), config("6"), `max_cpu: "16" -> "4"`,
			func() { fake.pipelinePolicy["max_cpu"] = "16" }, func() int { return len(fake.pipelinePuts) })
	})
	t.Run("provenance policy", func(t *testing.T) {
		fake := newOrganisationPolicyFake(t)
		config := func(mode string) string {
			return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_provenance_policy" "default" {
  mode = %q
}
`, mode)
		}
		testOrganisationConcurrentChange(t, config("enforce"), config("warn"), `mode: "off" -> "enforce"`,
			func() { fake.provenanceMode = "off" }, func() int { return fake.provenancePuts })
	})
}
