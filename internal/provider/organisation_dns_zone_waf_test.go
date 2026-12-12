// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	wafFakeOrganisationZone = "acme.ankra.cc"
	wafFakeClusterZone      = "prod.acme.ankra.cc"
	wafFakeHostname         = "sparql.prod.acme.ankra.cc"
	wafFakeTimestamp        = "2026-11-29T12:00:00Z"
)

type wafFakePolicy struct {
	Mode        string `json:"mode"`
	Sensitivity string `json:"sensitivity"`
}

type wafFakeRuleInput struct {
	Action      string   `json:"action"`
	Hostname    string   `json:"hostname"`
	Description string   `json:"description"`
	PathPrefix  string   `json:"path_prefix"`
	Methods     []string `json:"methods"`
	Sources     []string `json:"sources"`
	RuleIDs     []int    `json:"rule_ids"`
	Enabled     *bool    `json:"enabled"`
}

type wafFakeZone struct {
	identifier string
	parent     string
	own        *wafFakePolicy
	hostnames  map[string]wafFakePolicy
}

// wafFake mirrors the edge WAF routes (cluster go/internal/dnsrecordsapi/waf.go
// and Ankra Cloud behind it): bodies with unknown fields are refused, a cluster
// zone inherits from the organisation zone above it, rules list broadest zone
// first, a replace resets every member it is not sent, and an unconditional
// block or allow is refused.
type wafFake struct {
	*routeFake
	zones      map[string]*wafFakeZone
	rules      []map[string]any
	ruleWrites []map[string]json.RawMessage
	nextRule   int
	isDisabled bool
}

func newWAFFake(t *testing.T) *wafFake {
	fake := &wafFake{routeFake: newRouteFake(t), zones: map[string]*wafFakeZone{
		wafFakeOrganisationZone: {identifier: "zone-org", hostnames: map[string]wafFakePolicy{}},
		wafFakeClusterZone:      {identifier: "zone-prod", parent: wafFakeOrganisationZone, hostnames: map[string]wafFakePolicy{}},
	}}
	base := "/api/v1/org/dns/zones/{zone}/waf"
	fake.handle("GET "+base, fake.zoneHandler(func(writer http.ResponseWriter, _ *http.Request, name string, _ *wafFakeZone) {
		fake.writeSettings(writer, name)
	}))
	fake.handle("PUT "+base, fake.zoneHandler(func(writer http.ResponseWriter, request *http.Request, name string, zone *wafFakeZone) {
		policy, isValid := fake.decodePolicy(writer, request)
		if !isValid {
			return
		}
		zone.own = &policy
		fake.writeSettings(writer, name)
	}))
	fake.handle("DELETE "+base, fake.zoneHandler(func(writer http.ResponseWriter, _ *http.Request, name string, zone *wafFakeZone) {
		zone.own = nil
		fake.writeSettings(writer, name)
	}))
	fake.handle("PUT "+base+"/hostnames/{hostname}", fake.zoneHandler(func(writer http.ResponseWriter, request *http.Request, name string, zone *wafFakeZone) {
		hostname := request.PathValue("hostname")
		if hostname != name && !strings.HasSuffix(hostname, "."+name) {
			writeJSON(t, writer, http.StatusBadRequest, map[string]any{"detail": "hostname is not in the zone", "reason": "hostname_outside_zone"})
			return
		}
		policy, isValid := fake.decodePolicy(writer, request)
		if !isValid {
			return
		}
		zone.hostnames[hostname] = policy
		fake.writeSettings(writer, name)
	}))
	fake.handle("DELETE "+base+"/hostnames/{hostname}", fake.zoneHandler(func(writer http.ResponseWriter, request *http.Request, name string, zone *wafFakeZone) {
		if _, present := zone.hostnames[request.PathValue("hostname")]; !present {
			writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "hostname policy not found"})
			return
		}
		delete(zone.hostnames, request.PathValue("hostname"))
		fake.writeSettings(writer, name)
	}))
	fake.handle("GET "+base+"/rules", fake.zoneHandler(func(writer http.ResponseWriter, _ *http.Request, name string, zone *wafFakeZone) {
		listed := []map[string]any{}
		for _, scope := range []string{zone.parent, name} {
			for _, rule := range fake.rules {
				if scope != "" && rule["set_at_zone"] == scope {
					listed = append(listed, rule)
				}
			}
		}
		writeJSON(t, writer, http.StatusOK, map[string]any{"rules": listed})
	}))
	fake.handle("POST "+base+"/rules", fake.zoneHandler(func(writer http.ResponseWriter, request *http.Request, name string, zone *wafFakeZone) {
		input, isValid := fake.decodeRule(writer, request)
		if !isValid {
			return
		}
		fake.nextRule++
		rule := map[string]any{"id": fmt.Sprintf("9e000000-0000-4000-8000-%012d", fake.nextRule), "zone_id": zone.identifier, "set_at_zone": name, "created_at": wafFakeTimestamp}
		wafFakeApplyRule(rule, input)
		fake.rules = append(fake.rules, rule)
		writeJSON(t, writer, http.StatusCreated, map[string]any{"rule": rule})
	}))
	fake.handle("PUT "+base+"/rules/{rule_id}", fake.zoneHandler(func(writer http.ResponseWriter, request *http.Request, name string, _ *wafFakeZone) {
		rule := fake.ruleAt(name, request.PathValue("rule_id"))
		if rule == nil {
			writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "rule not found"})
			return
		}
		input, isValid := fake.decodeRule(writer, request)
		if !isValid {
			return
		}
		wafFakeApplyRule(rule, input)
		writeJSON(t, writer, http.StatusOK, map[string]any{"rule": rule})
	}))
	fake.handle("DELETE "+base+"/rules/{rule_id}", fake.zoneHandler(func(writer http.ResponseWriter, request *http.Request, name string, _ *wafFakeZone) {
		if fake.ruleAt(name, request.PathValue("rule_id")) == nil {
			writeJSON(t, writer, http.StatusNotFound, map[string]any{"detail": "rule not found"})
			return
		}
		fake.rules = slices.DeleteFunc(fake.rules, func(rule map[string]any) bool { return rule["id"] == request.PathValue("rule_id") })
		writer.WriteHeader(http.StatusNoContent)
	}))
	return fake
}

// zoneHandler answers 404 while the edge_waf flag is off and for a zone the
// organisation does not host, as the platform does.
func (fake *wafFake) zoneHandler(serve func(http.ResponseWriter, *http.Request, string, *wafFakeZone)) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		if fake.isDisabled {
			writeJSON(fake.t, writer, http.StatusNotFound, map[string]any{"detail": "Not Found"})
			return
		}
		name := strings.TrimSuffix(strings.ToLower(request.PathValue("zone")), ".")
		zone := fake.zones[name]
		if zone == nil {
			writeJSON(fake.t, writer, http.StatusNotFound, map[string]any{"detail": "DNS zone not found."})
			return
		}
		serve(writer, request, name, zone)
	}
}

func (fake *wafFake) decodeStrict(writer http.ResponseWriter, request *http.Request, into any) (json.RawMessage, bool) {
	body, readError := io.ReadAll(request.Body)
	if readError != nil {
		fake.t.Errorf("reading WAF request body: %v", readError)
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(into) != nil {
		writeJSON(fake.t, writer, http.StatusBadRequest, map[string]any{"detail": "Invalid WAF request body."})
		return nil, false
	}
	return body, true
}

func (fake *wafFake) decodePolicy(writer http.ResponseWriter, request *http.Request) (wafFakePolicy, bool) {
	var policy wafFakePolicy
	if _, isValid := fake.decodeStrict(writer, request, &policy); !isValid {
		return policy, false
	}
	if !slices.Contains([]string{"block", "monitor", "off"}, policy.Mode) || !slices.Contains([]string{"standard", "strict"}, policy.Sensitivity) {
		writeJSON(fake.t, writer, http.StatusBadRequest, map[string]any{"detail": "mode and sensitivity are required", "reason": "invalid_policy"})
		return policy, false
	}
	return policy, true
}

func (fake *wafFake) decodeRule(writer http.ResponseWriter, request *http.Request) (wafFakeRuleInput, bool) {
	var input wafFakeRuleInput
	body, isValid := fake.decodeStrict(writer, request, &input)
	if !isValid {
		return input, false
	}
	var members map[string]json.RawMessage
	_ = json.Unmarshal(body, &members)
	fake.ruleWrites = append(fake.ruleWrites, members)
	hasCondition := input.PathPrefix != "" || len(input.Methods) > 0 || len(input.Sources) > 0
	switch {
	case !slices.Contains([]string{"block", "allow", "skip_rules"}, input.Action):
		writeJSON(fake.t, writer, http.StatusBadRequest, map[string]any{"detail": "invalid action", "reason": "invalid_rule"})
		return input, false
	case input.Action != "skip_rules" && !hasCondition:
		writeJSON(fake.t, writer, http.StatusBadRequest, map[string]any{"detail": "block and allow need a condition", "reason": "invalid_rule"})
		return input, false
	}
	return input, true
}

func wafFakeApplyRule(rule map[string]any, input wafFakeRuleInput) {
	rule["action"] = input.Action
	rule["description"] = input.Description
	rule["hostname"] = nil
	if input.Hostname != "" {
		rule["hostname"] = input.Hostname
	}
	rule["path_prefix"] = nil
	if input.PathPrefix != "" {
		rule["path_prefix"] = input.PathPrefix
	}
	rule["methods"] = append([]string{}, input.Methods...)
	rule["sources"] = append([]string{}, input.Sources...)
	rule["rule_ids"] = append([]int{}, input.RuleIDs...)
	rule["enabled"] = input.Enabled == nil || *input.Enabled
	rule["updated_at"] = wafFakeTimestamp
}

func (fake *wafFake) ruleAt(zone string, ruleID string) map[string]any {
	for _, rule := range fake.rules {
		if rule["id"] == ruleID && rule["set_at_zone"] == zone {
			return rule
		}
	}
	return nil
}

func (fake *wafFake) writeSettings(writer http.ResponseWriter, name string) {
	zone := fake.zones[name]
	waf := wafFakePolicy{Mode: "block", Sensitivity: "standard"}
	if zone.own != nil {
		waf = *zone.own
	}
	effective := map[string]any{"mode": "block", "sensitivity": "standard", "source": "default", "source_zone": nil}
	for scope := name; scope != ""; scope = fake.zones[scope].parent {
		if own := fake.zones[scope].own; own != nil {
			effective = map[string]any{"mode": own.Mode, "sensitivity": own.Sensitivity, "source": "zone", "source_zone": scope}
			break
		}
	}
	hostnames := []map[string]any{}
	for scope := name; scope != ""; scope = fake.zones[scope].parent {
		for hostname, policy := range fake.zones[scope].hostnames {
			if hostname == name || strings.HasSuffix(hostname, "."+name) {
				hostnames = append(hostnames, map[string]any{"hostname": hostname, "waf": policy, "set_at_zone": scope, "updated_at": wafFakeTimestamp})
			}
		}
	}
	writeJSON(fake.t, writer, http.StatusOK, map[string]any{"waf_settings": map[string]any{
		"zone_id": zone.identifier, "zone_name": name, "waf": waf, "inherits": zone.own == nil, "effective": effective, "hostnames": hostnames,
	}})
}

func wafTestConfig(fake *wafFake, zoneMode string, hostnameSensitivity string, skipRuleBody string, blockRuleAction string) string {
	return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_organisation_dns_zone_waf" "prod" {
  zone        = %[1]q
  mode        = %[2]q
  sensitivity = "strict"
}

resource "ankra_organisation_dns_zone_waf_hostname" "sparql" {
  zone        = %[1]q
  hostname    = %[3]q
  mode        = "off"
  sensitivity = %[4]q
}

resource "ankra_organisation_dns_zone_waf_rule" "sparql" {
  zone        = %[1]q
  action      = "skip_rules"
  hostname    = %[3]q
  path_prefix = "/sparql"
  rule_ids    = [942151, 920420]
%[5]s}

resource "ankra_organisation_dns_zone_waf_rule" "office" {
  zone    = %[1]q
  action  = %[6]q
  methods = ["POST"]
  sources = ["192.0.2.0/24", "2001:db8::/32"]
}

data "ankra_organisation_dns_zone_waf" "prod" {
  zone = %[1]q

  depends_on = [
    ankra_organisation_dns_zone_waf.prod,
    ankra_organisation_dns_zone_waf_hostname.sparql,
  ]
}
`, wafFakeClusterZone, zoneMode, wafFakeHostname, hostnameSensitivity, skipRuleBody, blockRuleAction)
}

func wafRuleImportID(name string) resource.ImportStateIdFunc {
	return func(state *terraform.State) (string, error) {
		rule := state.RootModule().Resources["ankra_organisation_dns_zone_waf_rule."+name]
		if rule == nil {
			return "", fmt.Errorf("rule %s not in state", name)
		}
		return rule.Primary.Attributes["zone"] + "/" + rule.Primary.ID, nil
	}
}

func TestAccOrganisationDNSZoneWAFLifecycle(t *testing.T) {
	fake := newWAFFake(t)
	describedSkipRule := "  description = \"SPARQL queries look like SQL injection\"\n"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			prod := fake.zones[wafFakeClusterZone]
			if prod.own != nil || len(prod.hostnames) != 0 || len(fake.rules) != 0 {
				return fmt.Errorf("destroy must make the zone inherit and remove the hostname policy and rules, left %+v %v %v", prod.own, prod.hostnames, fake.rules)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: wafTestConfig(fake, "monitor", "standard", describedSkipRule, "block"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_organisation_dns_zone_waf.prod", "id", wafFakeClusterZone),
					resource.TestCheckResourceAttr("ankra_organisation_dns_zone_waf.prod", "zone_id", "zone-prod"),
					resource.TestCheckResourceAttr("ankra_organisation_dns_zone_waf_hostname.sparql", "id", wafFakeClusterZone+"/"+wafFakeHostname),
					resource.TestCheckResourceAttr("ankra_organisation_dns_zone_waf_rule.sparql", "enabled", "true"),
					resource.TestCheckResourceAttr("ankra_organisation_dns_zone_waf_rule.sparql", "rule_ids.#", "2"),
					resource.TestCheckNoResourceAttr("ankra_organisation_dns_zone_waf_rule.sparql", "methods"),
					resource.TestCheckNoResourceAttr("ankra_organisation_dns_zone_waf_rule.office", "hostname"),
					resource.TestCheckNoResourceAttr("ankra_organisation_dns_zone_waf_rule.office", "path_prefix"),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "inherits", "false"),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "mode", "monitor"),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "effective_mode", "monitor"),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "effective_sensitivity", "strict"),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "effective_source", "zone"),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "effective_source_zone", wafFakeClusterZone),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "hostnames.#", "1"),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "hostnames.0.mode", "off"),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "hostnames.0.set_at_zone", wafFakeClusterZone),
					func(_ *terraform.State) error {
						if own := fake.zones[wafFakeClusterZone].own; own == nil || *own != (wafFakePolicy{Mode: "monitor", Sensitivity: "strict"}) {
							return fmt.Errorf("the zone holds %+v", own)
						}
						return nil
					},
				),
			},
			{
				Config: wafTestConfig(fake, "monitor", "standard", describedSkipRule, "block"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: wafTestConfig(fake, "block", "strict", "  enabled = false\n", "allow"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("ankra_organisation_dns_zone_waf.prod", plancheck.ResourceActionUpdate),
						plancheck.ExpectResourceAction("ankra_organisation_dns_zone_waf_hostname.sparql", plancheck.ResourceActionUpdate),
						plancheck.ExpectResourceAction("ankra_organisation_dns_zone_waf_rule.sparql", plancheck.ResourceActionUpdate),
						plancheck.ExpectResourceAction("ankra_organisation_dns_zone_waf_rule.office", plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("ankra_organisation_dns_zone_waf_rule.sparql", "enabled", "false"),
					resource.TestCheckNoResourceAttr("ankra_organisation_dns_zone_waf_rule.sparql", "description"),
					resource.TestCheckResourceAttr("ankra_organisation_dns_zone_waf_rule.office", "action", "allow"),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "hostnames.0.sensitivity", "strict"),
					func(_ *terraform.State) error {
						for _, write := range fake.ruleWrites[len(fake.ruleWrites)-2:] {
							if _, present := write["description"]; present {
								return fmt.Errorf("a removed description must not be sent, sent %s", write["description"])
							}
							if string(write["enabled"]) == "" {
								return fmt.Errorf("enabled must always be sent, a replace resets it")
							}
						}
						return nil
					},
				),
			},
			{
				ResourceName:      "ankra_organisation_dns_zone_waf.prod",
				ImportState:       true,
				ImportStateId:     wafFakeClusterZone,
				ImportStateVerify: true,
			},
			{
				ResourceName:      "ankra_organisation_dns_zone_waf_hostname.sparql",
				ImportState:       true,
				ImportStateId:     wafFakeClusterZone + "/" + wafFakeHostname,
				ImportStateVerify: true,
			},
			{
				ResourceName:      "ankra_organisation_dns_zone_waf_rule.sparql",
				ImportState:       true,
				ImportStateIdFunc: wafRuleImportID("sparql"),
				ImportStateVerify: true,
			},
			{
				ResourceName:      "ankra_organisation_dns_zone_waf_rule.office",
				ImportState:       true,
				ImportStateIdFunc: wafRuleImportID("office"),
				ImportStateVerify: true,
			},
			{
				PreConfig: func() {
					fake.zones[wafFakeClusterZone].own = nil
					delete(fake.zones[wafFakeClusterZone].hostnames, wafFakeHostname)
				},
				Config:             wafTestConfig(fake, "block", "strict", "  enabled = false\n", "allow"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// TestAccOrganisationDNSZoneWAFInheritedZoneReadsTheZoneAbove reads a cluster
// zone without a policy of its own: it follows the organisation zone, and a
// rule set there is not one the cluster zone can manage.
func TestAccOrganisationDNSZoneWAFInheritedZoneReadsTheZoneAbove(t *testing.T) {
	fake := newWAFFake(t)
	fake.zones[wafFakeOrganisationZone].own = &wafFakePolicy{Mode: "monitor", Sensitivity: "standard"}
	fake.rules = append(fake.rules, map[string]any{
		"id": "9e000000-0000-4000-8000-0000000000aa", "zone_id": "zone-org", "set_at_zone": wafFakeOrganisationZone, "hostname": nil,
		"description": "", "action": "block", "path_prefix": "/admin", "methods": []string{}, "sources": []string{}, "rule_ids": []int{},
		"enabled": true, "created_at": wafFakeTimestamp, "updated_at": wafFakeTimestamp,
	})
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fake.providerBlock() + `
data "ankra_organisation_dns_zone_waf" "prod" {
  zone = "prod.acme.ankra.cc"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "inherits", "true"),
					resource.TestCheckNoResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "mode"),
					resource.TestCheckNoResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "sensitivity"),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "effective_mode", "monitor"),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "effective_source_zone", wafFakeOrganisationZone),
					resource.TestCheckResourceAttr("data.ankra_organisation_dns_zone_waf.prod", "hostnames.#", "0"),
				),
			},
			{
				Config: fake.providerBlock() + `
resource "ankra_organisation_dns_zone_waf" "prod" {
  zone = "prod.acme.ankra.cc"
  mode = "block"
}
`,
				ResourceName:  "ankra_organisation_dns_zone_waf.prod",
				ImportState:   true,
				ImportStateId: wafFakeClusterZone,
				ExpectError:   regexp.MustCompile(`Cannot import non-existent remote object`),
			},
			{
				Config: fake.providerBlock() + `
resource "ankra_organisation_dns_zone_waf_rule" "admin" {
  zone        = "prod.acme.ankra.cc"
  action      = "block"
  path_prefix = "/admin"
}
`,
				ResourceName:  "ankra_organisation_dns_zone_waf_rule.admin",
				ImportState:   true,
				ImportStateId: wafFakeClusterZone + "/9e000000-0000-4000-8000-0000000000aa",
				ExpectError:   regexp.MustCompile(`Cannot import non-existent remote object`),
			},
		},
	})
}

func TestAccOrganisationDNSZoneWAFFlagOff(t *testing.T) {
	fake := newWAFFake(t)
	fake.isDisabled = true
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fake.providerBlock() + `
resource "ankra_organisation_dns_zone_waf" "prod" {
  zone = "prod.acme.ankra.cc"
  mode = "block"
}
`,
				ExpectError: regexp.MustCompile(`edge_waf\s+flag\s+is\s+off`),
			},
		},
	})
}

func TestAccOrganisationDNSZoneWAFRejectsInvalidConfiguration(t *testing.T) {
	fake := newWAFFake(t)
	invalid := []struct {
		body    string
		message string
	}{
		{`resource "ankra_organisation_dns_zone_waf" "prod" {
  zone = "Prod.acme.ankra.cc"
  mode = "block"
}`, `Invalid DNS name`},
		{`resource "ankra_organisation_dns_zone_waf" "prod" {
  zone        = "prod.acme.ankra.cc"
  mode        = "deny"
  sensitivity = "paranoid"
}`, `"deny" is not accepted`},
		{`resource "ankra_organisation_dns_zone_waf_hostname" "other" {
  zone     = "prod.acme.ankra.cc"
  hostname = "www.example.com"
  mode     = "off"
}`, `Hostname outside the zone`},
		{`resource "ankra_organisation_dns_zone_waf_rule" "everything" {
  zone   = "prod.acme.ankra.cc"
  action = "block"
}`, `Unconditional block refused`},
		{`resource "ankra_organisation_dns_zone_waf_rule" "skip" {
  zone        = "prod.acme.ankra.cc"
  action      = "skip_rules"
  path_prefix = "/sparql"
}`, `skip_rules needs rule_ids`},
		{`resource "ankra_organisation_dns_zone_waf_rule" "allow" {
  zone     = "prod.acme.ankra.cc"
  action   = "allow"
  methods  = ["GET"]
  rule_ids = [942100]
}`, `rule_ids needs action skip_rules`},
		{`resource "ankra_organisation_dns_zone_waf_rule" "skip" {
  zone     = "prod.acme.ankra.cc"
  action   = "skip_rules"
  rule_ids = [900000]
}`, `900000 is not accepted`},
		{`resource "ankra_organisation_dns_zone_waf_rule" "office" {
  zone    = "prod.acme.ankra.cc"
  action  = "allow"
  sources = ["192.0.2.1/24"]
}`, `write it as "192.0.2.0/24"`},
		{`resource "ankra_organisation_dns_zone_waf_rule" "office" {
  zone    = "prod.acme.ankra.cc"
  action  = "allow"
  methods = ["get"]
}`, `"get" is not accepted`},
		{`resource "ankra_organisation_dns_zone_waf_rule" "office" {
  zone    = "prod.acme.ankra.cc"
  action  = "allow"
  methods = []
}`, `Empty methods`},
	}
	steps := make([]resource.TestStep, 0, len(invalid))
	for _, configuration := range invalid {
		steps = append(steps, resource.TestStep{
			Config:      fake.providerBlock() + configuration.body + "\n",
			ExpectError: regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(configuration.message), " ", `\s+`)),
		})
	}
	resource.ParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
	if served := fake.served(); len(served) != 0 {
		t.Errorf("an invalid configuration reached the platform: %v", served)
	}
}
