// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// pagesFake is one site, handbook, and the organisation's Pages rules.
type pagesFake struct {
	*routeFake
	isGone          bool
	hasDomains      bool
	hasSharing      bool
	networks        []any
	headers         map[string]any
	domains         []map[string]any
	servingHostname string
	grants          []map[string]any
	shares          []map[string]any
	rules           map[string]any
	rulesVersion    int
	ruleWrites      []string
	refusedRule     string
	breaking        map[string]any
}

func newPagesFake(t *testing.T) *pagesFake {
	fake := &pagesFake{routeFake: newRouteFake(t), hasDomains: true, hasSharing: true, networks: []any{},
		headers: map[string]any{"is_indexing_allowed": true, "is_framing_allowed": false},
		rules: map[string]any{"public_by": "publishers", "guests_by": "publishers", "guest_domains": []any{}, "guest_longest_days": 90,
			"unhold_by": "admins", "networks": []any{}, "default_audience": "organisation"},
		breaking: map[string]any{"sites": []any{}, "guests": []any{}, "closed_sites": []any{}}}
	refuse := func(writer http.ResponseWriter, status int, code, message string) {
		writeJSON(t, writer, status, map[string]any{"detail": code, "code": code, "message": message})
	}
	const base = "/api/v1/org/pages/sites/handbook"
	site := func(needsSharing bool, handler http.HandlerFunc) http.HandlerFunc {
		return func(writer http.ResponseWriter, request *http.Request) {
			switch {
			case fake.isGone:
				refuse(writer, http.StatusNotFound, "pages_site_not_found", "Site not found.")
			case needsSharing && !fake.hasSharing:
				refuse(writer, http.StatusNotFound, "pages_sharing_unavailable", "Sharing a site with named people is not available for this organisation yet.")
			default:
				handler(writer, request)
			}
		}
	}
	fake.handle("GET "+base, site(false, func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, map[string]any{"name": "handbook", "access": map[string]any{"mode": "named", "allowed_networks": fake.networks}})
	}))
	fake.handle("PUT "+base+"/networks", site(false, func(writer http.ResponseWriter, request *http.Request) {
		var body map[string][]any
		decodeJSON(t, request, &body)
		fake.networks = body["allowed_networks"]
		writeJSON(t, writer, http.StatusOK, map[string]any{"allowed_networks": fake.networks})
	}))
	fake.handle("GET "+base+"/headers", site(false, func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, fake.headers)
	}))
	fake.handle("PUT "+base+"/headers", site(false, func(writer http.ResponseWriter, request *http.Request) {
		fake.headers = map[string]any{}
		decodeJSON(t, request, &fake.headers)
		writeJSON(t, writer, http.StatusOK, fake.headers)
	}))
	fake.registerDomains(t, base, site, refuse)
	fake.registerGrants(t, base, site, refuse)
	fake.registerRules(t, refuse)
	return fake
}

type (
	pagesSiteWrapper func(needsSharing bool, handler http.HandlerFunc) http.HandlerFunc
	pagesRefuse      func(writer http.ResponseWriter, status int, code, message string)
)

func (fake *pagesFake) registerDomains(t *testing.T, base string, site pagesSiteWrapper, refuse pagesRefuse) {
	fake.handle("GET "+base+"/domains", site(false, func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, map[string]any{"items": fake.domains, "enabled": fake.hasDomains, "limit": 10})
	}))
	fake.handle("POST "+base+"/domains", site(false, func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]string
		decodeJSON(t, request, &body)
		if !fake.hasDomains {
			refuse(writer, http.StatusNotFound, "pages_custom_domains_unavailable", "Custom domains are not available for Ankra Pages yet.")
			return
		}
		for _, domain := range fake.domains {
			if domain["hostname"] == body["hostname"] {
				refuse(writer, http.StatusConflict, "pages_domain_claimed", "One of the organisation's sites already claims that hostname.")
				return
			}
		}
		hostname := body["hostname"]
		domain := map[string]any{"hostname": hostname, "is_apex": false, "status": "pending", "state": "waiting_for_dns", "url": "https://" + hostname,
			"is_primary": false, "dns_records": []any{
				map[string]any{"type": "CNAME", "name": hostname, "value": "handbook.pages.example", "purpose": "routing"},
				map[string]any{"type": "TXT", "name": "_ankra-pages." + hostname, "value": "ankra-pages=token", "purpose": "ownership"}}}
		fake.domains = append(fake.domains, domain)
		writeJSON(t, writer, http.StatusCreated, domain)
	}))
	fake.handle("DELETE "+base+"/domains/{hostname}", site(false, func(writer http.ResponseWriter, request *http.Request) {
		kept := []map[string]any{}
		for _, domain := range fake.domains {
			if domain["hostname"] != request.PathValue("hostname") {
				kept = append(kept, domain)
			}
		}
		if len(kept) == len(fake.domains) {
			refuse(writer, http.StatusNotFound, "pages_domain_not_found", "Custom domain not found.")
			return
		}
		fake.domains = kept
		writer.WriteHeader(http.StatusNoContent)
	}))
	choose := func(isPrimary bool) http.HandlerFunc {
		return site(false, func(writer http.ResponseWriter, request *http.Request) {
			hostname := request.PathValue("hostname")
			if isPrimary && fake.servingHostname != "*" && fake.servingHostname != hostname {
				refuse(writer, http.StatusConflict, "pages_domain_not_serving", "That hostname does not serve the site yet.")
				return
			}
			for _, domain := range fake.domains {
				if isPrimary {
					domain["is_primary"] = domain["hostname"] == hostname
				} else if domain["hostname"] == hostname {
					domain["is_primary"] = false
				}
			}
			writeJSON(t, writer, http.StatusOK, map[string]any{})
		})
	}
	fake.handle("PUT "+base+"/domains/{hostname}/primary", choose(true))
	fake.handle("DELETE "+base+"/domains/{hostname}/primary", choose(false))
}

func (fake *pagesFake) registerGrants(t *testing.T, base string, site pagesSiteWrapper, refuse pagesRefuse) {
	fake.handle("GET "+base+"/sharing", site(true, func(writer http.ResponseWriter, _ *http.Request) {
		writeJSON(t, writer, http.StatusOK, map[string]any{"grants": fake.grants})
	}))
	fake.handle("POST "+base+"/grants", site(true, func(writer http.ResponseWriter, request *http.Request) {
		var body struct {
			Subjects []map[string]any `json:"subjects"`
			EndsAt   any              `json:"ends_at"`
			Notify   *bool            `json:"notify"`
		}
		decodeJSON(t, request, &body)
		if len(body.Subjects) != 1 || body.Notify == nil {
			t.Errorf("unexpected share %+v", body)
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		grant := body.Subjects[0]
		for _, existing := range fake.grants {
			if grant["role"] != nil && existing["role"] == grant["role"] {
				refuse(writer, http.StatusConflict, "pages_grant_exists", "The site is already shared with them.")
				return
			}
		}
		fake.shares = append(fake.shares, map[string]any{"kind": grant["kind"], "notify": *body.Notify})
		if grant["email"] == "member@example.com" {
			grant = map[string]any{"kind": "member", "user_id": "user-1"}
		}
		grant["id"] = fmt.Sprintf("5d0c0000-0000-4000-8000-%012d", len(fake.shares))
		grant["ends_at"], grant["has_ended"] = body.EndsAt, false
		fake.grants = append(fake.grants, grant)
		writeJSON(t, writer, http.StatusCreated, map[string]any{"grants": []any{grant}, "emails": []any{}})
	}))
	find := func(handler func(writer http.ResponseWriter, request *http.Request, index int)) http.HandlerFunc {
		return site(true, func(writer http.ResponseWriter, request *http.Request) {
			for index, grant := range fake.grants {
				if grant["id"] == request.PathValue("grant") {
					handler(writer, request, index)
					return
				}
			}
			refuse(writer, http.StatusNotFound, "pages_grant_not_found", "Grant not found.")
		})
	}
	fake.handle("PATCH "+base+"/grants/{grant}", find(func(writer http.ResponseWriter, request *http.Request, index int) {
		var body map[string]any
		decodeJSON(t, request, &body)
		fake.grants[index]["ends_at"] = body["ends_at"]
		writeJSON(t, writer, http.StatusOK, fake.grants[index])
	}))
	fake.handle("DELETE "+base+"/grants/{grant}", find(func(writer http.ResponseWriter, _ *http.Request, index int) {
		fake.grants = append(fake.grants[:index], fake.grants[index+1:]...)
		writer.WriteHeader(http.StatusNoContent)
	}))
}

func (fake *pagesFake) registerRules(t *testing.T, refuse pagesRefuse) {
	answer := func(writer http.ResponseWriter) {
		writeJSON(t, writer, http.StatusOK, map[string]any{"rules": fake.rules, "version": fake.rulesVersion, "in_force": fake.rulesVersion > 0,
			"breaking": fake.breaking, "change": nil, "changes": []any{}})
	}
	fake.handle("GET /api/v1/org/pages/rules", func(writer http.ResponseWriter, _ *http.Request) {
		if !fake.hasSharing {
			refuse(writer, http.StatusNotFound, "pages_sharing_unavailable", "Sharing a site with named people is not available for this organisation yet.")
			return
		}
		answer(writer)
	})
	fake.handle("PUT /api/v1/org/pages/rules", func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]any
		decodeJSON(t, request, &body)
		key, _ := body["key"].(string)
		if body["expected_version"] != float64(fake.rulesVersion) {
			refuse(writer, http.StatusConflict, "pages_rules_stale", "The organisation's Pages rules changed since you read them.")
			return
		}
		if key == fake.refusedRule {
			refuse(writer, http.StatusUnprocessableEntity, "pages_rule_invalid", "A list with only IPv6 networks lets nobody in.")
			return
		}
		fake.rules[key] = body["value"]
		fake.rulesVersion++
		fake.ruleWrites = append(fake.ruleWrites, key)
		answer(writer)
	})
}

func pagesRun(t *testing.T, check func() error, steps ...resource.TestStep) {
	t.Helper()
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             func(_ *terraform.State) error { return check() },
		Steps:                    steps,
	})
}

func pagesExpectAction(address string, action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, action)}}
}

func pagesUnavailable() *regexp.Regexp {
	return regexp.MustCompile(`not\s+available\s+for`)
}

func TestAccPagesCustomDomain(t *testing.T) {
	fake := newPagesFake(t)
	fake.hasDomains = false
	const address = "ankra_pages_custom_domain.test"
	config := func(hostname string) string {
		return fake.providerBlock() + fmt.Sprintf(`resource "ankra_pages_custom_domain" "test" {
  site_name = "handbook"
  hostname  = %q
}
output "routing" { value = ankra_pages_custom_domain.test.dns_records[1].type }`, hostname)
	}
	pagesRun(t, func() error {
		if len(fake.domains) != 0 {
			return fmt.Errorf("the hostname is still claimed")
		}
		return nil
	},
		resource.TestStep{Config: config("*.example.com"), ExpectError: regexp.MustCompile("Invalid hostname")},
		resource.TestStep{Config: config("www.example.com"), ExpectError: pagesUnavailable()},
		resource.TestStep{PreConfig: func() { fake.hasDomains = true }, Config: config("www.example.com"), Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(address, "id", "handbook/www.example.com"),
			resource.TestCheckResourceAttr(address, "dns_records.0.purpose", "ownership"),
			resource.TestCheckResourceAttr(address, "dns_records.0.name", "_ankra-pages.www.example.com"),
			resource.TestCheckResourceAttr(address, "status", "pending"),
			resource.TestCheckOutput("routing", "CNAME"),
		)},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateId: "handbook/www.example.com"},
		resource.TestStep{PreConfig: func() { fake.hasDomains = false; fake.domains[0]["state"] = "serving" }, Config: config("www.example.com"),
			Check: resource.TestCheckResourceAttr(address, "state", "serving")},
		resource.TestStep{PreConfig: func() { fake.hasDomains = true; fake.domains = nil }, Config: config("www.example.com"),
			ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionCreate)},
		resource.TestStep{Config: config("docs.example.com"), ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionDestroyBeforeCreate)},
	)
}

func TestAccPagesPrimaryDomain(t *testing.T) {
	fake := newPagesFake(t)
	for _, hostname := range []string{"www.example.com", "docs.example.com"} {
		fake.domains = append(fake.domains, map[string]any{"hostname": hostname, "is_primary": false})
	}
	const address = "ankra_pages_primary_domain.test"
	config := func(hostname string) string {
		return fake.providerBlock() + fmt.Sprintf(`resource "ankra_pages_primary_domain" "test" {
  site_name = "handbook"
  hostname  = %q
}`, hostname)
	}
	primary := func(wanted string) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			for _, domain := range fake.domains {
				if domain["is_primary"] != (domain["hostname"] == wanted) {
					return fmt.Errorf("%v is_primary = %v, wanted %s", domain["hostname"], domain["is_primary"], wanted)
				}
			}
			return nil
		}
	}
	pagesRun(t, func() error { return primary("")(nil) },
		resource.TestStep{Config: config("www.example.com"), ExpectError: regexp.MustCompile(`apply again\s+once`)},
		resource.TestStep{PreConfig: func() { fake.servingHostname = "*"; fake.domains[1]["is_primary"] = true }, Config: config("www.example.com"),
			ExpectError: regexp.MustCompile("terraform import")},
		resource.TestStep{PreConfig: func() { fake.domains[1]["is_primary"] = false }, Config: config("www.example.com"), Check: primary("www.example.com")},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateId: "handbook"},
		resource.TestStep{Config: config("docs.example.com"), ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionUpdate), Check: primary("docs.example.com")},
	)
}

func TestAccPagesSiteNetworks(t *testing.T) {
	fake := newPagesFake(t)
	fake.networks = []any{"198.51.100.0/24"}
	const address = "ankra_pages_site_networks.test"
	config := func(networks string) string {
		return fake.providerBlock() + `resource "ankra_pages_site_networks" "test" {
  site_name        = "handbook"
  allowed_networks = ` + networks + `
}`
	}
	pagesRun(t, func() error {
		if len(fake.networks) != 0 {
			return fmt.Errorf("the networks are still %v", fake.networks)
		}
		return nil
	},
		resource.TestStep{Config: config(`[]`), ExpectError: regexp.MustCompile("No networks")},
		resource.TestStep{Config: config(`["203.0.113.7/24"]`), ExpectError: regexp.MustCompile(`203\.0\.113\.0/24`)},
		resource.TestStep{Config: config(`["203.0.113.0/24"]`), ExpectError: regexp.MustCompile("terraform import")},
		resource.TestStep{PreConfig: func() { fake.networks = []any{} }, Config: config(`["203.0.113.0/24", "2001:db8::/32"]`)},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateId: "handbook"},
		resource.TestStep{Config: config(`["192.0.2.0/24"]`), ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionUpdate)},
		resource.TestStep{PreConfig: func() { fake.networks = []any{} }, Config: config(`["192.0.2.0/24"]`),
			ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionCreate)},
	)
}

func TestAccPagesSiteHeaders(t *testing.T) {
	fake := newPagesFake(t)
	fake.headers["is_framing_allowed"] = true
	const address = "ankra_pages_site_headers.test"
	config := func(body string) string {
		return fake.providerBlock() + `resource "ankra_pages_site_headers" "test" {
  site_name = "handbook"
  ` + body + `
}`
	}
	pagesRun(t, func() error {
		if fake.headers["is_indexing_allowed"] != true || fake.headers["is_framing_allowed"] != false {
			return fmt.Errorf("the headers were not reset: %v", fake.headers)
		}
		return nil
	},
		resource.TestStep{Config: config(`is_indexing_allowed = false`), ExpectError: regexp.MustCompile("terraform import")},
		resource.TestStep{PreConfig: func() { fake.headers["is_framing_allowed"] = false }, Config: config(`is_indexing_allowed = false`),
			Check: resource.TestCheckResourceAttr(address, "is_framing_allowed", "false")},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateId: "handbook"},
		resource.TestStep{Config: config(`is_framing_allowed = true`), ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionUpdate),
			Check: resource.TestCheckResourceAttr(address, "is_indexing_allowed", "true")},
		resource.TestStep{PreConfig: func() { fake.isGone = true }, Config: config(`is_framing_allowed = true`), PlanOnly: true, ExpectNonEmptyPlan: true},
		resource.TestStep{PreConfig: func() { fake.isGone = false }, Config: config(`is_framing_allowed = true`)},
	)
}

func TestAccPagesSiteGrant(t *testing.T) {
	fake := newPagesFake(t)
	const address = "ankra_pages_site_grant.test"
	config := func(body string) string {
		return fake.providerBlock() + `resource "ankra_pages_site_grant" "test" {
  site_name = "handbook"
  ` + body + `
}`
	}
	importID := func(state *terraform.State) (string, error) {
		return "handbook/" + state.RootModule().Resources[address].Primary.ID, nil
	}
	guest := `email = "guest@partner.example"
  allow_outside_organisation = true
  ends_at = "2027-02-01T00:00:00Z"`
	pagesRun(t, func() error {
		if len(fake.grants) != 0 {
			return fmt.Errorf("the site is still shared: %v", fake.grants)
		}
		for _, share := range fake.shares {
			if share["notify"] != false {
				return fmt.Errorf("a share emailed somebody without being asked to: %v", share)
			}
		}
		return nil
	},
		resource.TestStep{Config: config(``), ExpectError: regexp.MustCompile("Set exactly one")},
		resource.TestStep{Config: config("role = \"viewer\"\n  user_id = \"user-1\""), ExpectError: regexp.MustCompile("Set exactly one")},
		resource.TestStep{Config: config("email = \"guest@partner.example\"\n  ends_at = \"2027-02-01T00:00:00Z\""),
			ExpectError: regexp.MustCompile("allow_outside_organisation")},
		resource.TestStep{Config: config("domain = \"partner.example\"\n  allow_outside_organisation = true"), ExpectError: regexp.MustCompile("always ends")},
		resource.TestStep{Config: config(`role = "viewer"`), Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(address, "kind", "role"),
			resource.TestCheckNoResourceAttr(address, "ends_at"),
			resource.TestCheckResourceAttr(address, "send_email", "false"),
		)},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID},
		resource.TestStep{Config: config("role = \"viewer\"\n  ends_at = \"2027-02-01T01:00:00+01:00\""),
			ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionUpdate)},
		resource.TestStep{PreConfig: func() { fake.hasSharing = false }, Config: config(`role = "viewer"`), ExpectError: pagesUnavailable()},
		resource.TestStep{PreConfig: func() { fake.hasSharing = true }, Config: config(guest),
			ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionDestroyBeforeCreate),
			Check:            resource.TestCheckResourceAttr(address, "kind", "guest")},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID},
		resource.TestStep{PreConfig: func() { fake.grants = nil }, Config: config(guest), ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionCreate)},
		resource.TestStep{Config: config(`email = "member@example.com"
  allow_outside_organisation = true
  ends_at = "2027-02-01T00:00:00Z"`), Check: resource.TestCheckResourceAttr(address, "kind", "member")},
	)
}

func TestAccPagesSiteGrant_existing(t *testing.T) {
	fake := newPagesFake(t)
	fake.grants = []map[string]any{{"id": "5d0c0000-0000-4000-8000-000000000009", "kind": "role", "role": "viewer", "ends_at": nil, "has_ended": false}}
	pagesRun(t, func() error { return nil }, resource.TestStep{Config: fake.providerBlock() + `resource "ankra_pages_site_grant" "test" {
  site_name = "handbook"
  role      = "viewer"
}`, ExpectError: regexp.MustCompile("import it")})
}

func TestAccPagesSiteNetworks_warnsWhenCleared(t *testing.T) {
	fake := newPagesFake(t)
	warnings := &addonFixWarnings{}
	config := func(siteName string) string {
		return fake.providerBlock() + `resource "ankra_pages_site_networks" "test" {
  site_name        = "` + siteName + `"
  allowed_networks = ["203.0.113.0/24"]
}`
	}
	const cleared = "Site handbook opens from more networks"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: warnings.factories(),
		Steps: []resource.TestStep{
			{Config: config("handbook"), Check: func(_ *terraform.State) error {
				if warnings.count(cleared) != 0 {
					return fmt.Errorf("setting the networks warned that they are cleared")
				}
				return nil
			}},
			{Config: config("launch"), PlanOnly: true, ExpectNonEmptyPlan: true},
			{PreConfig: func() {
				if warningError := warnings.expect(cleared); warningError != nil {
					t.Error("moving the resource: ", warningError)
				}
				warnings.reset()
			}, Config: config("handbook"), Destroy: true},
		},
	})
	if warningError := warnings.expect(cleared); warningError != nil {
		t.Error("destroying the resource: ", warningError)
	}
}

// TestAccPagesRules_partlySaved: the rules saved before a refused one are in
// state, so the next plan starts from them instead of creating anew.
func TestAccPagesRules_partlySaved(t *testing.T) {
	fake := newPagesFake(t)
	fake.refusedRule = "networks"
	const address = "ankra_pages_rules.test"
	config := func(networks string) string {
		return fake.providerBlock() + `resource "ankra_pages_rules" "test" {
  public_by = "nobody"
  networks  = [` + networks + `]
}`
	}
	pagesRun(t, func() error {
		if len(fake.ruleWrites) != 1 {
			return fmt.Errorf("wrote %v, want public_by once", fake.ruleWrites)
		}
		return nil
	},
		resource.TestStep{Config: config(`"2001:db8::/32"`), ExpectError: regexp.MustCompile(`already changed\s+public_by`)},
		resource.TestStep{Config: config(``), ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionDestroyBeforeCreate),
			Check: resource.TestCheckResourceAttr(address, "public_by", "nobody")},
	)
}

func TestAccPagesRules(t *testing.T) {
	fake := newPagesFake(t)
	const address = "ankra_pages_rules.test"
	config := func(body string) string {
		return fake.providerBlock() + "resource \"ankra_pages_rules\" \"test\" {\n  " + body + "\n}"
	}
	first := "public_by = \"nobody\"\n  guest_domains = [\"partner.example\"]"
	second := first + "\n  networks = [\"203.0.113.0/24\"]\n  guest_longest_days = 30"
	pagesRun(t, func() error {
		if fake.rules["public_by"] != "nobody" || fake.rulesVersion == 0 {
			return fmt.Errorf("destroying the resource changed the rules: %v", fake.rules)
		}
		return nil
	},
		resource.TestStep{Config: config(``), ExpectError: regexp.MustCompile("Set at least one rule")},
		resource.TestStep{Config: config(`guest_longest_days = 45`), ExpectError: regexp.MustCompile("30 or 90")},
		resource.TestStep{PreConfig: func() { fake.hasSharing = false }, Config: config(first), ExpectError: pagesUnavailable()},
		resource.TestStep{PreConfig: func() { fake.hasSharing = true }, Config: config(first), Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(address, "unhold_by", "admins"),
			resource.TestCheckResourceAttr(address, "guest_domains.#", "1"),
			func(_ *terraform.State) error {
				if len(fake.ruleWrites) != 2 {
					return fmt.Errorf("only the configured rules are written, got %v", fake.ruleWrites)
				}
				return nil
			},
		)},
		resource.TestStep{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateId: "pages_rules"},
		resource.TestStep{PreConfig: func() {
			fake.breaking = map[string]any{"sites": []any{map[string]any{"name": "launch"}}, "guests": []any{}, "closed_sites": []any{}}
		}, Config: config(second), ConfigPlanChecks: pagesExpectAction(address, plancheck.ResourceActionUpdate)},
		resource.TestStep{PreConfig: func() { fake.refusedRule = "networks" }, Config: config(first + "\n  networks = [\"2001:db8::/32\"]\n  guest_longest_days = 90"),
			ExpectError: regexp.MustCompile(`already changed\s+guest_longest_days`)},
		resource.TestStep{PreConfig: func() { fake.refusedRule = "" }, Config: config(second)},
	)
}

func TestAccPagesRules_inForce(t *testing.T) {
	fake := newPagesFake(t)
	fake.rulesVersion = 3
	config := func(value string) string {
		return fake.providerBlock() + `resource "ankra_pages_rules" "test" { public_by = "` + value + `" }`
	}
	pagesRun(t, func() error {
		if len(fake.ruleWrites) != 0 {
			return fmt.Errorf("adopting the rules wrote %v", fake.ruleWrites)
		}
		return nil
	},
		resource.TestStep{Config: config("nobody"), ExpectError: regexp.MustCompile("terraform import")},
		resource.TestStep{Config: config("publishers")},
	)
}
