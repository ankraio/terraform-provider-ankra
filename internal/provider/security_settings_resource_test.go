// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// securitySettingsFake holds the organisation's fix deadlines the way the
// platform's securityapi does: a read answers the defaults (30 and 90) with
// is_default true until the first write; a write needs both deadlines, each
// 1 to 365, and from then on the deadlines are the organisation's own, even
// when they equal the defaults, because the platform has no reset.
type securitySettingsFake struct {
	*routeFake
	critical  int64
	high      int64
	isDefault bool
	writes    int
	updatedAt any
	// writeBodies records every write body as sent.
	writeBodies []map[string]json.RawMessage
}

func newSecuritySettingsFake(t *testing.T) *securitySettingsFake {
	fake := &securitySettingsFake{routeFake: newRouteFake(t), critical: 30, high: 90, isDefault: true}
	fake.handle("GET /api/v1/org/security/settings", func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, fake.settings())
	})
	fake.handle("PUT /api/v1/org/security/settings", func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]json.RawMessage
		decodeJSON(t, request, &body)
		fake.writeBodies = append(fake.writeBodies, body)
		var critical, high *int64
		if raw, present := body["critical_fix_days"]; present {
			_ = json.Unmarshal(raw, &critical)
		}
		if raw, present := body["high_fix_days"]; present {
			_ = json.Unmarshal(raw, &high)
		}
		if critical == nil {
			writeJSON(t, writer, http.StatusBadRequest, map[string]any{"detail": "critical_fix_days is required"})
			return
		}
		if high == nil {
			writeJSON(t, writer, http.StatusBadRequest, map[string]any{"detail": "high_fix_days is required"})
			return
		}
		for field, days := range map[string]int64{"critical_fix_days": *critical, "high_fix_days": *high} {
			if days < 1 || days > 365 {
				writeJSON(t, writer, http.StatusBadRequest, map[string]any{"detail": field + " must be between 1 and 365"})
				return
			}
		}
		fake.critical, fake.high, fake.isDefault = *critical, *high, false
		fake.writes++
		fake.updatedAt = fmt.Sprintf("2026-11-28T15:%02d:00.123456Z", fake.writes)
		writeJSON(t, writer, http.StatusOK, fake.settings())
	})
	return fake
}

func (fake *securitySettingsFake) settings() map[string]any {
	return map[string]any{
		"critical_fix_days": fake.critical,
		"high_fix_days":     fake.high,
		"is_default":        fake.isDefault,
		"updated_at":        fake.updatedAt,
	}
}

// setOutsideTerraform is a change made in the portal.
func (fake *securitySettingsFake) setOutsideTerraform(critical int64, high int64) {
	fake.critical, fake.high, fake.isDefault = critical, high, false
	fake.updatedAt = "2026-11-27T09:00:00Z"
}

func TestAccSecuritySettingsLifecycle(t *testing.T) {
	fake := newSecuritySettingsFake(t)
	both := fake.providerBlock() + `
resource "ankra_security_settings" "goals" {
  critical_fix_days = 14
  high_fix_days     = 45
}
`
	criticalOnly := fake.providerBlock() + `
resource "ankra_security_settings" "goals" {
  critical_fix_days = 7
}
`
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			// Only critical was configured at the end, so destroy writes its
			// default back and keeps high, which an unset high_fix_days had
			// already set to its default of 90.
			if fake.critical != 30 || fake.high != 90 {
				return fmt.Errorf("destroy left critical %d and high %d; want 30 and 90", fake.critical, fake.high)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: both,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_security_settings.goals", "id", "security_settings"),
					resource.TestCheckResourceAttr("ankra_security_settings.goals", "critical_fix_days", "14"),
					resource.TestCheckResourceAttr("ankra_security_settings.goals", "high_fix_days", "45"),
					resource.TestCheckResourceAttr("ankra_security_settings.goals", "is_default", "false"),
					resource.TestCheckResourceAttr("ankra_security_settings.goals", "updated_at", "2026-11-28T15:01:00.123456Z"),
					func(_ *terraform.State) error {
						if fake.critical != 14 || fake.high != 45 {
							return fmt.Errorf("platform holds critical %d and high %d; want 14 and 45", fake.critical, fake.high)
						}
						return nil
					},
				),
			},
			{
				// Leaving high_fix_days out sets it to its default.
				Config: criticalOnly,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_security_settings.goals", "critical_fix_days", "7"),
					resource.TestCheckResourceAttr("ankra_security_settings.goals", "high_fix_days", "90"),
				),
			},
			{
				ResourceName:      "ankra_security_settings.goals",
				ImportState:       true,
				ImportStateId:     "security_settings",
				ImportStateVerify: true,
			},
			{
				// A deadline changed in the portal is drift and is written back.
				PreConfig: func() { fake.setOutsideTerraform(21, 60) },
				Config:    criticalOnly,
				Check: func(_ *terraform.State) error {
					if fake.critical != 7 || fake.high != 90 {
						return fmt.Errorf("drift was not corrected: critical %d, high %d", fake.critical, fake.high)
					}
					return nil
				},
			},
		},
	})
}

// TestAccSecuritySettingsSingleton holds the organisation-wide singleton
// rules: deadlines set outside Terraform are never taken over by a create,
// matching ones are adopted, and destroy resets only what the configuration
// set, so a portal change to the other deadline survives it.
func TestAccSecuritySettingsSingleton(t *testing.T) {
	fake := newSecuritySettingsFake(t)
	fake.setOutsideTerraform(10, 60)
	configuration := fake.providerBlock() + `
resource "ankra_security_settings" "goals" {
  critical_fix_days = 14
  high_fix_days     = 60
}
`
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      configuration,
				ExpectError: regexp.MustCompile("Security settings already set"),
			},
			{
				// The portal now holds what the configuration declares: adopt.
				PreConfig: func() {
					if fake.writes != 0 {
						t.Errorf("the refused create still wrote %d times", fake.writes)
					}
					fake.setOutsideTerraform(14, 60)
				},
				Config: configuration,
			},
			{
				Config: fake.providerBlock() + `
resource "ankra_security_settings" "goals" {
  critical_fix_days = 14
}
`,
			},
			{
				// high_fix_days is no longer configured; a portal change to it
				// must survive destroy.
				PreConfig: func() { fake.setOutsideTerraform(14, 120) },
				Config: fake.providerBlock() + `
resource "ankra_security_settings" "goals" {
  critical_fix_days = 14
}
`,
				Destroy: true,
			},
		},
		CheckDestroy: func(_ *terraform.State) error {
			if fake.critical != 30 || fake.high != 120 {
				return fmt.Errorf("destroy left critical %d and high %d; want the default 30 and the portal's 120", fake.critical, fake.high)
			}
			return nil
		},
	})
}

// TestAccSecuritySettingsDestroyWritesNothingWhenUnchanged: the platform has
// no reset, so destroy sends no write when the deadlines it would write back
// are the ones in force already.
func TestAccSecuritySettingsDestroyWritesNothingWhenUnchanged(t *testing.T) {
	fake := newSecuritySettingsFake(t)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + `
resource "ankra_security_settings" "goals" {
  critical_fix_days = 30
  high_fix_days     = 90
}
`,
		}},
		CheckDestroy: func(_ *terraform.State) error {
			if fake.writes != 1 {
				return fmt.Errorf("want only the create's write, got %d writes", fake.writes)
			}
			return nil
		},
	})
}

// TestAccSecuritySettingsNeedsNoProject: the deadlines belong to the
// organisation, so an organisation with several projects and a provider
// without project_id can still manage them.
func TestAccSecuritySettingsNeedsNoProject(t *testing.T) {
	fake := newSecuritySettingsFake(t)
	listings := 0
	registerProjects(fake.routeFake, map[string]string{
		"platform": "11111111-1111-4111-8111-111111111111",
		"shop":     "22222222-2222-4222-8222-222222222222",
	}, &listings)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fake.providerBlock() + `
resource "ankra_security_settings" "goals" {
  high_fix_days = 60
}
`,
			Check: resource.TestCheckResourceAttr("ankra_security_settings.goals", "high_fix_days", "60"),
		}},
	})
}

func TestAccSecuritySettingsPlanTimeValidation(t *testing.T) {
	t.Parallel()

	fake := newSecuritySettingsFake(t)
	for _, config := range []string{
		`resource "ankra_security_settings" "goals" { critical_fix_days = 0 }`,
		`resource "ankra_security_settings" "goals" { high_fix_days = 366 }`,
	} {
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				Config:      fake.providerBlock() + config,
				ExpectError: regexp.MustCompile("Value out of range"),
			}},
		})
	}
	if served := fake.served(); len(served) != 0 {
		t.Errorf("plan-time refusals still sent %v", served)
	}
}
