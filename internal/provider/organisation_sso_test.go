// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

const (
	ssoTestOrganisation = "1f0c0000-0000-4000-8000-0000000000aa"
	ssoTestAdmin        = "2f0c0000-0000-4000-8000-0000000000bb"
	ssoTestTokenHolder  = "3f0c0000-0000-4000-8000-0000000000cc"
)

type ssoFake struct {
	*routeFake
	isFeatureOff bool
	connection   map[string]any
	domains      []map[string]any
	mappings     []any
	secrets      []string
	governed     int
	lookups      int
	lookupsUntil int
}

func newSSOFake(t *testing.T) *ssoFake {
	fake := &ssoFake{routeFake: newRouteFake(t), mappings: []any{}, domains: []map[string]any{}}
	const base = "/api/v1/org/organisation/" + ssoTestOrganisation + "/sso"
	refuse := func(writer http.ResponseWriter, status int, detail string) {
		writeJSON(t, writer, status, map[string]any{"detail": detail})
	}
	answer := func(writer http.ResponseWriter) {
		writeJSON(t, writer, http.StatusOK, map[string]any{"is_available": true, "connection": fake.connection, "domains": fake.domains,
			"group_mappings": fake.mappings, "redirect_uri": "https://login.example.com/login/callback", "sign_in_url": nil,
			"governed_member_count": fake.governed, "suspended_member_count": 0})
	}
	route := func(pattern string, needsConnection bool, handler http.HandlerFunc) {
		method, path, _ := strings.Cut(pattern, " ")
		fake.handle(method+" "+base+path, func(writer http.ResponseWriter, request *http.Request) {
			switch {
			case fake.isFeatureOff:
				refuse(writer, http.StatusNotFound, "Not Found")
			case needsConnection && fake.connection == nil:
				refuse(writer, http.StatusNotFound, "Single sign-on is not configured for this organisation")
			default:
				handler(writer, request)
			}
		})
	}
	route("GET ", false, func(writer http.ResponseWriter, _ *http.Request) { answer(writer) })
	route("PUT ", false, func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]string
		decodeJSON(t, request, &body)
		if fake.connection == nil {
			fake.connection = newSSOTestConnection()
			fake.connection["issuer"], fake.connection["client_id"] = body["issuer"], body["client_id"]
		} else if fake.connection["issuer"] != body["issuer"] || fake.connection["client_id"] != body["client_id"] {
			refuse(writer, http.StatusForbidden, "An API token cannot change which identity provider signs in to this organisation")
			return
		}
		fake.secrets = append(fake.secrets, body["client_secret"])
		answer(writer)
	})
	route("PATCH ", true, func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]any
		decodeJSON(t, request, &body)
		if body["is_enabled"] == true && !slices.ContainsFunc(fake.domains, func(domain map[string]any) bool { return domain["is_verified"] == true }) {
			refuse(writer, http.StatusConflict, "Verify at least one email domain before enabling single sign-on")
			return
		}
		members, _ := body["break_glass_user_ids"].([]any)
		if body["enforcement"] == "required" && fake.connection["enforcement"] != "required" && !slices.Contains(members, any(ssoTestTokenHolder)) {
			body["break_glass_user_ids"] = append(members, ssoTestTokenHolder)
		}
		for key, value := range body {
			fake.connection[key] = value
		}
		answer(writer)
	})
	route("DELETE ", true, func(writer http.ResponseWriter, _ *http.Request) {
		if fake.connection["is_enabled"] == true {
			t.Error("a connection that is switched on was removed")
		}
		fake.connection, fake.domains, fake.mappings = nil, []map[string]any{}, []any{}
		writeJSON(t, writer, http.StatusOK, map[string]any{"success": true})
	})
	route("PUT /group-mappings", true, func(writer http.ResponseWriter, request *http.Request) {
		var body map[string][]any
		decodeJSON(t, request, &body)
		fake.mappings = body["mappings"]
		answer(writer)
	})
	route("POST /domains", true, func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]string
		decodeJSON(t, request, &body)
		if !slices.ContainsFunc(fake.domains, func(domain map[string]any) bool { return domain["domain"] == body["domain"] }) {
			fake.domains = append(fake.domains, newSSOTestDomain(body["domain"], false))
		}
		answer(writer)
	})
	route("POST /domains/{domain}/verify", true, func(writer http.ResponseWriter, request *http.Request) {
		fake.lookups++
		if fake.lookups < fake.lookupsUntil {
			refuse(writer, http.StatusUnprocessableEntity, "No TXT record with the expected value was found")
			return
		}
		for _, domain := range fake.domains {
			if domain["id"] == request.PathValue("domain") {
				domain["is_verified"] = true
				answer(writer)
				return
			}
		}
		refuse(writer, http.StatusNotFound, "Domain not found")
	})
	route("DELETE /domains/{domain}", true, func(writer http.ResponseWriter, request *http.Request) {
		kept := slices.DeleteFunc(slices.Clone(fake.domains), func(domain map[string]any) bool { return domain["id"] == request.PathValue("domain") })
		if len(kept) == len(fake.domains) {
			refuse(writer, http.StatusNotFound, "Domain not found")
			return
		}
		fake.domains = kept
		answer(writer)
	})
	return fake
}

func newSSOTestConnection() map[string]any {
	return map[string]any{"id": "4f0c0000-0000-4000-8000-0000000000dd", "issuer": "https://idp.example.com", "client_id": "ankra", "is_enabled": false,
		"enforcement": "optional", "jit_enabled": true, "jit_default_role": "member", "reverify_interval_hours": 24,
		"break_glass_user_ids": []any{ssoTestTokenHolder}, "last_login_at": nil}
}

func newSSOTestDomain(domain string, isVerified bool) map[string]any {
	return map[string]any{"id": "claim-" + domain, "domain": domain, "verification_record_name": "_ankra-challenge." + domain,
		"verification_record_value": "ankra-domain-verification=token", "is_verified": isVerified}
}

func (fake *ssoFake) config(body string) string {
	return strings.Replace(fake.providerBlock(), "provider \"ankra\" {", "provider \"ankra\" {\n  organisation_id = \""+ssoTestOrganisation+"\"", 1) + body
}

func ssoAction(address string, action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, action)}}
}

func TestAccOrganisationSSOConnection(t *testing.T) {
	fake := newSSOFake(t)
	fake.isFeatureOff = true
	const address = "ankra_organisation_sso_connection.test"
	config := func(issuer, body string) string {
		return fake.config(fmt.Sprintf(`resource "ankra_organisation_sso_connection" "test" {
  issuer    = %q
  client_id = "ankra"
  %s
}
`, issuer, body))
	}
	const issuer = "https://idp.example.com"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if fake.connection != nil {
				return fmt.Errorf("the connection is still there")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: config(issuer, ``), ExpectError: regexp.MustCompile("Set exactly one of client_secret")},
			{Config: config("http://idp.example.com", `client_secret = "first"`), ExpectError: regexp.MustCompile("Invalid issuer")},
			{Config: config(issuer, `client_secret = "first"`), ExpectError: regexp.MustCompile("Not Found")},
			{PreConfig: func() { fake.isFeatureOff = false; fake.connection = newSSOTestConnection() }, Config: config(issuer, `client_secret = "first"`),
				ExpectError: regexp.MustCompile(`already\s+has a single sign-on`)},
			{PreConfig: func() { fake.connection = nil }, Config: config(issuer, `client_secret = "first"`), Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(address, "deletion_protection", "true"),
				resource.TestCheckResourceAttr(address, "redirect_uri", "https://login.example.com/login/callback"),
			)},
			{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"client_secret"}},
			{Config: config(issuer, `client_secret = "second"`), ConfigPlanChecks: ssoAction(address, plancheck.ResourceActionUpdate),
				Check: func(_ *terraform.State) error {
					if !slices.Equal(fake.secrets, []string{"first", "second"}) {
						return fmt.Errorf("unexpected secrets sent: %d", len(fake.secrets))
					}
					return nil
				}},
			{Config: config("https://other.example.com", `client_secret = "second"`), ExpectError: regexp.MustCompile("cannot change the identity provider")},
			{Config: fake.config(``), ExpectError: regexp.MustCompile("connection is protected")},
			{Config: config(issuer, "client_secret = \"second\"\n  deletion_protection = false"), Check: func(_ *terraform.State) error {
				if len(fake.secrets) != 2 {
					return fmt.Errorf("changing the protection sent a secret")
				}
				fake.connection["is_enabled"] = true
				return nil
			}},
			{Config: fake.config(``), ExpectError: regexp.MustCompile("still switched on")},
			{PreConfig: func() { fake.connection["is_enabled"] = false }, Config: config(issuer, "client_secret = \"second\"\n  deletion_protection = false")},
			{PreConfig: func() { fake.connection = nil }, Config: config(issuer, "client_secret = \"second\"\n  deletion_protection = false"),
				ConfigPlanChecks: ssoAction(address, plancheck.ResourceActionCreate)},
		},
	})
}

func TestAccOrganisationSSOConnection_writeOnlySecret(t *testing.T) {
	fake := newSSOFake(t)
	const address = "ankra_organisation_sso_connection.test"
	config := func(secret string, version int) string {
		return fake.config(fmt.Sprintf(`resource "ankra_organisation_sso_connection" "test" {
  issuer                   = "https://idp.example.com"
  client_id                = "ankra"
  client_secret_wo         = %q
  client_secret_wo_version = %d
  deletion_protection      = false
}
`, secret, version))
	}
	sent := func(wanted ...string) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			if !slices.Equal(fake.secrets, wanted) {
				return fmt.Errorf("sent %d secrets, wanted %d", len(fake.secrets), len(wanted))
			}
			return nil
		}
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		Steps: []resource.TestStep{
			{Config: config("first", 1), Check: resource.ComposeAggregateTestCheckFunc(sent("first"),
				resource.TestCheckNoResourceAttr(address, "client_secret_wo"), resource.TestCheckNoResourceAttr(address, "client_secret"))},
			{Config: config("second", 1), Check: sent("first")},
			{Config: config("second", 2), Check: sent("first", "second")},
		},
	})
}

func TestAccOrganisationSSODomain(t *testing.T) {
	fake := newSSOFake(t)
	fake.connection, fake.lookupsUntil = newSSOTestConnection(), 3
	const claim, verification = "ankra_organisation_sso_domain.test", "ankra_organisation_sso_domain_verification.test"
	config := func(timeout int) string {
		return fake.config(fmt.Sprintf(`resource "ankra_organisation_sso_domain" "test" { domain = "example.com" }
resource "ankra_organisation_sso_domain_verification" "test" {
  domain_id       = ankra_organisation_sso_domain.test.id
  timeout_minutes = %d
}
data "ankra_organisation_sso" "test" { depends_on = [ankra_organisation_sso_domain_verification.test] }
`, timeout))
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if len(fake.domains) != 0 {
				return fmt.Errorf("the domain is still claimed")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: fake.config(`resource "ankra_organisation_sso_domain" "test" { domain = "Example.com" }`), ExpectError: regexp.MustCompile("Invalid domain")},
			{Config: config(0), ExpectError: regexp.MustCompile("No TXT record")},
			{Config: config(1), Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(claim, "verification_record_name", "_ankra-challenge.example.com"),
				resource.TestCheckResourceAttr(verification, "id", "claim-example.com"),
				resource.TestCheckResourceAttr("data.ankra_organisation_sso.test", "domains.0.is_verified", "true"),
				resource.TestCheckResourceAttr("data.ankra_organisation_sso.test", "issuer", "https://idp.example.com"),
			)},
			{ResourceName: claim, ImportState: true, ImportStateVerify: true},
			{ResourceName: verification, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"timeout_minutes"}},
			{PreConfig: func() { fake.domains[0]["is_verified"] = false }, Config: config(1), ConfigPlanChecks: ssoAction(verification, plancheck.ResourceActionCreate)},
			{PreConfig: func() { fake.domains = []map[string]any{} }, Config: config(1), ConfigPlanChecks: ssoAction(claim, plancheck.ResourceActionCreate)},
		},
	})
}

func TestAccOrganisationSSOPolicy(t *testing.T) {
	fake := newSSOFake(t)
	fake.connection = newSSOTestConnection()
	const address = "ankra_organisation_sso_policy.test"
	config := func(isEnabled bool, enforcement string, members ...string) string {
		return fake.config(fmt.Sprintf(`resource "ankra_organisation_sso_policy" "test" {
  is_enabled           = %t
  enforcement          = %q
  break_glass_user_ids = ["%s"]
}
`, isEnabled, enforcement, strings.Join(members, `", "`)))
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if fake.connection["is_enabled"] != true || fake.connection["enforcement"] != "required" {
				return fmt.Errorf("destroying the resource changed the policy: %v", fake.connection)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: config(false, "required", ssoTestAdmin), ExpectError: regexp.MustCompile("switched off")},
			{Config: config(true, "optional", "nobody"), ExpectError: regexp.MustCompile("Invalid break-glass members")},
			{Config: config(true, "optional", ssoTestAdmin), ExpectError: regexp.MustCompile("Verify at least one email domain")},
			{PreConfig: func() { fake.domains = []map[string]any{newSSOTestDomain("example.com", true)} }, Config: config(true, "required", ssoTestAdmin),
				ExpectError: regexp.MustCompile("Nobody has signed in")},
			{Config: config(true, "optional", ssoTestAdmin), Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(address, "reverify_interval_hours", "24"),
				resource.TestCheckResourceAttr(address, "jit_enabled", "true"),
			)},
			{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateId: "sso_policy"},
			{PreConfig: func() { fake.connection["last_login_at"] = "2026-12-26T10:00:00Z" }, Config: config(true, "required", ssoTestAdmin),
				ConfigPlanChecks: ssoAction(address, plancheck.ResourceActionUpdate), ExpectNonEmptyPlan: true},
			{Config: config(true, "required", ssoTestAdmin, ssoTestTokenHolder), ConfigPlanChecks: ssoAction(address, plancheck.ResourceActionNoop)},
			{PreConfig: func() { fake.isFeatureOff = true }, Config: config(true, "required", ssoTestAdmin, ssoTestTokenHolder), ExpectError: regexp.MustCompile("Not Found")},
			{PreConfig: func() { fake.isFeatureOff = false }, Config: config(true, "required", ssoTestAdmin, ssoTestTokenHolder),
				ConfigPlanChecks: ssoAction(address, plancheck.ResourceActionNoop)},
		},
	})
}

func TestAccOrganisationSSOPolicy_stored(t *testing.T) {
	fake := newSSOFake(t)
	fake.connection = newSSOTestConnection()
	fake.connection["reverify_interval_hours"] = 8
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{Config: fake.config(`resource "ankra_organisation_sso_policy" "test" {
  is_enabled           = false
  break_glass_user_ids = ["` + ssoTestTokenHolder + `"]
}`), ExpectError: regexp.MustCompile("terraform import")}},
	})
}

func TestAccOrganisationSSOGroupMappings(t *testing.T) {
	fake := newSSOFake(t)
	const address = "ankra_organisation_sso_group_mappings.test"
	config := func(roles string) string {
		return fake.config(`resource "ankra_organisation_sso_group_mappings" "test" { roles = ` + roles + ` }`)
	}
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if len(fake.mappings) != 0 {
				return fmt.Errorf("the mappings are still there")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: config(`{ platform = "owner" }`), ExpectError: regexp.MustCompile("Invalid group mappings")},
			{Config: config(`{ platform = "admin" }`), ExpectError: regexp.MustCompile("not configured")},
			{PreConfig: func() {
				fake.connection = newSSOTestConnection()
				fake.mappings = []any{map[string]any{"group": "sales", "role": "member"}}
			}, Config: config(`{ platform = "admin" }`), ExpectError: regexp.MustCompile("terraform import")},
			{PreConfig: func() { fake.mappings = []any{} }, Config: config(`{ platform = "admin", sales = "read-only" }`)},
			{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateId: "sso_group_mappings"},
			{Config: config(`{ platform = "admin" }`), ConfigPlanChecks: ssoAction(address, plancheck.ResourceActionUpdate),
				Check: resource.TestCheckNoResourceAttr(address, "roles.sales")},
			{PreConfig: func() { fake.mappings = []any{} }, Config: config(`{ platform = "admin" }`), ConfigPlanChecks: ssoAction(address, plancheck.ResourceActionCreate)},
		},
	})
}

// TestAccOrganisationSSO_destroyWhileEnabled: Terraform removes the mappings
// and the domains before the connection, so a destroy that cannot finish must
// stop before the first of them.
func TestAccOrganisationSSO_destroyWhileEnabled(t *testing.T) {
	fake := newSSOFake(t)
	everything := fake.config(`resource "ankra_organisation_sso_connection" "test" {
  issuer              = "https://idp.example.com"
  client_id           = "ankra"
  client_secret       = "first"
  deletion_protection = false
}
resource "ankra_organisation_sso_domain" "test" {
  for_each   = toset(["example.com", "example.org"])
  domain     = each.key
  depends_on = [ankra_organisation_sso_connection.test]
}
resource "ankra_organisation_sso_group_mappings" "test" {
  roles      = { platform = "admin" }
  depends_on = [ankra_organisation_sso_connection.test]
}
`)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: everything},
			{PreConfig: func() {
				fake.connection["is_enabled"] = true
				fake.domains[0]["is_verified"], fake.domains[1]["is_verified"] = true, true
			}, Config: everything, Destroy: true, ExpectError: regexp.MustCompile("still switched on")},
			{PreConfig: func() {
				if len(fake.domains) != 2 || len(fake.mappings) != 1 {
					t.Errorf("the refused destroy left %d domains and %d mappings", len(fake.domains), len(fake.mappings))
				}
				fake.connection["is_enabled"] = false
			}, Config: everything, Destroy: true},
		},
	})
}

func TestAccOrganisationSSO_removalWhileEnabled(t *testing.T) {
	domain := func(argument string) string {
		return `resource "ankra_organisation_sso_domain" "test" {
  domain = "example.com"
  ` + argument + `
}
`
	}
	mappings := func(argument string) string {
		return `resource "ankra_organisation_sso_group_mappings" "test" {
  roles = { platform = "admin" }
  ` + argument + `
}
`
	}
	for name, removal := range map[string]struct {
		config           func(string) string
		refusal, warning string
		left             func(*ssoFake) int
	}{
		"domain":   {domain, "Members sign in through", "People on example.com can no longer sign in", func(fake *ssoFake) int { return len(fake.domains) - 1 }},
		"mappings": {mappings, "Roles follow these group mappings", "Roles no longer follow the groups", func(fake *ssoFake) int { return len(fake.mappings) }},
	} {
		t.Run(name, func(subtest *testing.T) {
			fake := newSSOFake(subtest)
			fake.connection = newSSOTestConnection()
			fake.domains = []map[string]any{newSSOTestDomain("example.org", true)}
			warnings := &addonFixWarnings{}
			resource.ParallelTest(subtest, resource.TestCase{
				ProtoV6ProviderFactories: warnings.factories(),
				Steps: []resource.TestStep{
					{Config: fake.config(removal.config(""))},
					{PreConfig: func() {
						fake.connection["is_enabled"] = true
						for _, claimed := range fake.domains {
							claimed["is_verified"] = true
						}
					}, Config: fake.config(""), ExpectError: regexp.MustCompile(removal.refusal)},
					{PreConfig: func() {
						if warningError := warnings.expect(removal.warning); warningError != nil {
							subtest.Error(warningError)
						}
						if removal.left(fake) != 1 {
							subtest.Error("the refused destroy removed something")
						}
					}, Config: fake.config(removal.config("allow_removal_while_enabled = true"))},
					{Config: fake.config(""), Check: func(_ *terraform.State) error {
						if removal.left(fake) != 0 {
							return fmt.Errorf("the allowed destroy removed nothing")
						}
						return nil
					}},
				},
			})
		})
	}
}

func TestAccOrganisationSSOConnection_replacedElsewhere(t *testing.T) {
	fake := newSSOFake(t)
	config := fake.config(`resource "ankra_organisation_sso_connection" "test" {
  issuer              = "https://idp.example.com"
  client_id           = "ankra"
  client_secret       = "first"
  deletion_protection = false
}
`)
	const other = "5f0c0000-0000-4000-8000-0000000000ee"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if fake.connection == nil || fake.connection["id"] != other {
				return fmt.Errorf("the connection Terraform does not manage was removed")
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: config},
			{ResourceName: "ankra_organisation_sso_connection.test", ImportState: true, ImportStateId: other, ExpectError: regexp.MustCompile("non-existent")},
			{PreConfig: func() { fake.connection["id"] = other }, Config: config, ExpectError: regexp.MustCompile("terraform import <address> " + other)},
		},
	})
}
