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

// newMergeTrainFake is an application fake with a connected GitHub
// repository, repository-1.
func newMergeTrainFake(t *testing.T) *applicationFake {
	fake := newApplicationFake(t)
	fake.repositories["repository-1"] = map[string]any{"id": "repository-1", "provider": "github", "owner": "acme", "name": "platform", "application_id": nil}
	return fake
}

func mergeTrainSettingsConfig(fake *applicationFake, settings string) string {
	return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_pipeline_merge_train" "platform" {
  repository_id = "repository-1"
  enabled       = true
%s
}
`, settings)
}

// TestAccPipelineMergeTrainSettings pins auto_admit, auto_admit_criterion,
// infrastructure_recovery and trusted_head_run: a create sends what the
// configuration names, an update sends only what changed (an unchanged
// auto_admit or trusted_head_run is never re-sent, which a service account
// token may not switch on), and an import reads them all back.
func TestAccPipelineMergeTrainSettings(t *testing.T) {
	fake := newMergeTrainFake(t)
	initial := mergeTrainSettingsConfig(fake, `
  auto_admit              = "shadow"
  auto_admit_criterion    = "ready_shadow"
  infrastructure_recovery = true
  trusted_head_run        = true
`)
	recoveryOff := mergeTrainSettingsConfig(fake, `
  auto_admit              = "shadow"
  auto_admit_criterion    = "ready_shadow"
  infrastructure_recovery = false
  trusted_head_run        = true
`)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: initial,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_pipeline_merge_train.platform", "auto_admit", "shadow"),
					resource.TestCheckResourceAttr("ankra_pipeline_merge_train.platform", "auto_admit_criterion", "ready_shadow"),
					resource.TestCheckResourceAttr("ankra_pipeline_merge_train.platform", "infrastructure_recovery", "true"),
					resource.TestCheckResourceAttr("ankra_pipeline_merge_train.platform", "trusted_head_run", "true"),
					resource.TestCheckResourceAttr("ankra_pipeline_merge_train.platform", "max_cars", "1"),
					func(*terraform.State) error {
						body := fake.lastBody("set merge train")
						for field, want := range map[string]string{
							"auto_admit": `"shadow"`, "auto_admit_criterion": `"ready_shadow"`,
							"infrastructure_recovery": "true", "trusted_head_run": "true",
						} {
							if got := string(body[field]); got != want {
								return fmt.Errorf("create sent %s=%s, want %s", field, got, want)
							}
						}
						if _, sent := body["max_cars"]; sent {
							return fmt.Errorf("an unset max_cars was sent: %s", body["max_cars"])
						}
						return nil
					},
				),
			},
			{
				Config: recoveryOff,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_pipeline_merge_train.platform", "infrastructure_recovery", "false"),
					resource.TestCheckResourceAttr("ankra_pipeline_merge_train.platform", "auto_admit", "shadow"),
					func(*terraform.State) error {
						body := fake.lastBody("set merge train")
						if string(body["infrastructure_recovery"]) != "false" {
							return fmt.Errorf("the changed infrastructure_recovery was not sent: %v", body)
						}
						for _, field := range []string{"auto_admit", "auto_admit_criterion", "trusted_head_run"} {
							if _, sent := body[field]; sent {
								return fmt.Errorf("the unchanged %s was re-sent: %s", field, body[field])
							}
						}
						return nil
					},
				),
			},
			{
				// Removing the attributes keeps the platform's values.
				Config:   mergeTrainSettingsConfig(fake, ""),
				PlanOnly: true,
			},
			{
				ResourceName:                         "ankra_pipeline_merge_train.platform",
				ImportState:                          true,
				ImportStateId:                        "repository/repository-1",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "repository_id",
			},
		},
	})
}

// TestAccPipelineMergeTrainTrustedHeadRunUnsupported pins that a platform
// without trusted_head_run leaves it null when unset and fails the apply
// clearly when it is switched on, instead of recording a setting the
// platform ignored.
func TestAccPipelineMergeTrainTrustedHeadRunUnsupported(t *testing.T) {
	fake := newMergeTrainFake(t)
	fake.trustedHeadRunUnsupported = true
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: mergeTrainSettingsConfig(fake, `  auto_admit_criterion = "green"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("ankra_pipeline_merge_train.platform", "trusted_head_run"),
					resource.TestCheckResourceAttr("ankra_pipeline_merge_train.platform", "infrastructure_recovery", "false"),
				),
			},
			{
				Config:      mergeTrainSettingsConfig(fake, `  trusted_head_run = true`),
				ExpectError: regexp.MustCompile(`does not offer trusted_head_run yet`),
			},
		},
	})
}

// TestAccPipelineMergeTrainSettingsValidation pins the auto-admit enums.
func TestAccPipelineMergeTrainSettingsValidation(t *testing.T) {
	fake := newMergeTrainFake(t)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      mergeTrainSettingsConfig(fake, `  auto_admit = "always"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`expected one of: off, shadow, on`),
			},
			{
				Config:      mergeTrainSettingsConfig(fake, `  auto_admit_criterion = "eventually"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`expected one of: green, ready_shadow, ready`),
			},
		},
	})
}
