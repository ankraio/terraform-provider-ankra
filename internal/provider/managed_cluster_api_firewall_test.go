// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"ankra.io/terraform-provider-ankra/internal/client"
)

const managedAPIFirewallResource = "ankra_managed_cluster.cloud"

// managedAPIFirewallConfig is an Ankra Cloud Kubernetes cluster with the
// given api_firewall argument; an empty one leaves the block out.
func managedAPIFirewallConfig(fake *lanesFake, apiFirewall string) string {
	return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_managed_cluster" "cloud" {
  provider_name    = "ankracloud_k8s"
  name             = "tf-cloud"
  location         = "se-sto1"
  provider_options = jsonencode({ control_plane = "development" })
  node_pools       = { default = { size = "c2-4g", node_count = 1 } }
  %s
}
`, apiFirewall)
}

func managedAPIFirewallStoredRemotely(fake *lanesFake, stored map[string]any) {
	for _, cluster := range fake.clusters {
		cluster.apiFirewall = stored
	}
}

// TestAccManagedClusterAPIFirewallChangesInPlace pins the life of
// api_firewall on an Ankra Cloud Kubernetes cluster: the create sends it
// inside the provider's option object, every later change goes through PUT
// .../api-firewall and updates in place, a firewall changed outside
// Terraform is drift, an unset allowed_networks does not fight the empty
// list the platform reports, and removing the block turns the firewall off
// and stays off without a further plan.
func TestAccManagedClusterAPIFirewallChangesInPlace(t *testing.T) {
	lanesFastPolling(t)
	fake := newLanesFake(t)
	twoNetworks := managedAPIFirewallConfig(fake, `api_firewall = { enabled = true, allowed_networks = ["203.0.113.0/24", "2001:db8::/48"] }`)
	oneAddress := managedAPIFirewallConfig(fake, `api_firewall = { enabled = true, allowed_networks = ["198.51.100.7/32"] }`)
	nodesAndAnkraOnly := managedAPIFirewallConfig(fake, `api_firewall = { enabled = true }`)
	withoutBlock := managedAPIFirewallConfig(fake, "")
	updatesInPlace := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(managedAPIFirewallResource, plancheck.ResourceActionUpdate),
	}}
	plansNothing := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
	expectWrites := func(want ...map[string]any) resource.TestCheckFunc {
		return lanesCheck(func() error { return lanesExpect("api-firewall writes", fake.apiFirewallWrites, want) })
	}
	firstWrite := map[string]any{"enabled": true, "allowed_networks": []any{"198.51.100.7/32"}}
	nodesAndAnkraWrite := map[string]any{"enabled": true, "allowed_networks": []any{}}
	offWrite := map[string]any{"enabled": false, "allowed_networks": []any{}}

	var clusterID string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: twoNetworks,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(managedAPIFirewallResource, "api_firewall.enabled", "true"),
					resource.TestCheckResourceAttr(managedAPIFirewallResource, "api_firewall.allowed_networks.#", "2"),
					resource.TestCheckTypeSetElemAttr(managedAPIFirewallResource, "api_firewall.allowed_networks.*", "203.0.113.0/24"),
					resource.TestCheckTypeSetElemAttr(managedAPIFirewallResource, "api_firewall.allowed_networks.*", "2001:db8::/48"),
					resource.TestCheckResourceAttrWith(managedAPIFirewallResource, "cluster_id", func(value string) error {
						clusterID = value
						return nil
					}),
					lanesCheck(func() error {
						return lanesExpect("create options", fake.createBodies["ankracloud_k8s"][0]["ankracloud_k8s"], map[string]any{
							"control_plane": "development",
							"api_firewall":  map[string]any{"enabled": true, "allowed_networks": []any{"2001:db8::/48", "203.0.113.0/24"}},
						})
					}),
					expectWrites(),
				),
			},
			{Config: twoNetworks, ConfigPlanChecks: plansNothing},
			{
				Config:           oneAddress,
				ConfigPlanChecks: updatesInPlace,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrWith(managedAPIFirewallResource, "cluster_id", func(value string) error {
						return lanesExpect("cluster replaced", value, clusterID)
					}),
					resource.TestCheckResourceAttr(managedAPIFirewallResource, "api_firewall.allowed_networks.#", "1"),
					expectWrites(firstWrite),
				),
			},
			{
				PreConfig: func() {
					managedAPIFirewallStoredRemotely(fake, map[string]any{"enabled": false, "allowed_networks": []any{}})
				},
				Config:           oneAddress,
				ConfigPlanChecks: updatesInPlace,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(managedAPIFirewallResource, "api_firewall.enabled", "true"),
					expectWrites(firstWrite, firstWrite),
				),
			},
			{
				Config:           nodesAndAnkraOnly,
				ConfigPlanChecks: updatesInPlace,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(managedAPIFirewallResource, "api_firewall.enabled", "true"),
					resource.TestCheckNoResourceAttr(managedAPIFirewallResource, "api_firewall.allowed_networks.#"),
					expectWrites(firstWrite, firstWrite, nodesAndAnkraWrite),
				),
			},
			{Config: nodesAndAnkraOnly, ConfigPlanChecks: plansNothing},
			{
				Config:           withoutBlock,
				ConfigPlanChecks: updatesInPlace,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(managedAPIFirewallResource, "api_firewall.enabled"),
					expectWrites(firstWrite, firstWrite, nodesAndAnkraWrite, offWrite),
				),
			},
			{Config: withoutBlock, ConfigPlanChecks: plansNothing},
			{
				PreConfig: func() {
					managedAPIFirewallStoredRemotely(fake, map[string]any{"enabled": true, "allowed_networks": []any{"192.0.2.0/24"}})
				},
				Config:           withoutBlock,
				ConfigPlanChecks: updatesInPlace,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(managedAPIFirewallResource, "api_firewall.enabled"),
					expectWrites(firstWrite, firstWrite, nodesAndAnkraWrite, offWrite, offWrite),
				),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			return lanesExpect("creates", len(fake.createBodies["ankracloud_k8s"]), 1)
		},
	})
}

// TestAccManagedClusterAPIFirewallOnPlatformWithoutIt pins a platform that
// predates the API firewall: its status does not answer the field, so the
// recorded value is kept and plans nothing, and a change fails the apply
// clearly and replaces nothing.
func TestAccManagedClusterAPIFirewallOnPlatformWithoutIt(t *testing.T) {
	lanesFastPolling(t)
	fake := newLanesFake(t)
	fake.apiFirewallUnsupported = true
	enabled := managedAPIFirewallConfig(fake, `api_firewall = { enabled = true, allowed_networks = ["203.0.113.0/24"] }`)
	changed := managedAPIFirewallConfig(fake, `api_firewall = { enabled = true, allowed_networks = ["198.51.100.0/24"] }`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: enabled,
				Check:  resource.TestCheckResourceAttr(managedAPIFirewallResource, "api_firewall.enabled", "true"),
			},
			{
				Config:           enabled,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config:      changed,
				ExpectError: regexp.MustCompile(`has no API firewall yet`),
			},
			{
				Config:             changed,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if createsError := lanesExpect("creates", len(fake.createBodies["ankracloud_k8s"]), 1); createsError != nil {
				return createsError
			}
			return lanesExpect("deletes", len(fake.managedDeletes), 1)
		},
	})
}

// TestAccManagedClusterAPIFirewallAfterImport pins that an import reads the
// firewall back from the platform, and that the apply adopting the
// configuration sends the configured firewall where it differs, in place.
func TestAccManagedClusterAPIFirewallAfterImport(t *testing.T) {
	lanesFastPolling(t)
	fake := newLanesFake(t)
	existing := fake.addCluster("ankracloud_k8s", "tf-cloud", "online")
	existing.pools["default"] = map[string]any{
		"name": "default", "size": "c2-4g", "count": 1, "labels": map[string]any{}, "taints": []any{},
		"zone": "se-sto1", "root_volume_type": "standard", "root_volume_size_gb": 50,
	}
	existing.apiFirewall = map[string]any{"enabled": true, "allowed_networks": []any{"203.0.113.0/24"}}
	config := managedAPIFirewallConfig(fake, `api_firewall = { enabled = true, allowed_networks = ["203.0.113.0/24", "198.51.100.0/24"] }`)
	steps := lanesImportAdoptionSteps(managedAPIFirewallResource, "ankracloud_k8s/"+existing.id, config)
	steps[0].ImportStateCheck = func(states []*terraform.InstanceState) error {
		if len(states) != 1 {
			return fmt.Errorf("imported %d resources, want 1", len(states))
		}
		attributes := states[0].Attributes
		if attributes["api_firewall.enabled"] != "true" || attributes["api_firewall.allowed_networks.#"] != "1" {
			return fmt.Errorf("imported api_firewall %v, want the platform's", attributes)
		}
		return nil
	}
	steps[1].Check = resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(managedAPIFirewallResource, "cluster_id", existing.id),
		resource.TestCheckResourceAttr(managedAPIFirewallResource, "api_firewall.allowed_networks.#", "2"),
		lanesCheck(func() error {
			return lanesExpect("api-firewall writes", fake.apiFirewallWrites, []map[string]any{
				{"enabled": true, "allowed_networks": []any{"198.51.100.0/24", "203.0.113.0/24"}},
			})
		}),
	)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    steps,
		CheckDestroy: func(*terraform.State) error {
			return lanesExpect("creates", len(fake.createBodies["ankracloud_k8s"]), 0)
		},
	})
}

// TestAccManagedClusterAPIFirewallRefusalCarriesTheReason pins that the
// platform's refusal of a change reaches the practitioner with its reason,
// and that the refused change stays planned.
func TestAccManagedClusterAPIFirewallRefusalCarriesTheReason(t *testing.T) {
	lanesFastPolling(t)
	fake := newLanesFake(t)
	privateRange := managedAPIFirewallConfig(fake, `api_firewall = { enabled = true, allowed_networks = ["10.0.0.0/8"] }`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: managedAPIFirewallConfig(fake, "")},
			{
				Config:      privateRange,
				ExpectError: regexp.MustCompile(`(?s)Unable to change the API firewall.*is\s+a\s+private\s+range`),
			},
			{
				Config:             privateRange,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// TestAccManagedClusterAPIFirewallRefusedAtValidation pins what the plan
// refuses before anything is sent: another provider, a dev cluster, the
// firewall written inside provider_options, more networks than the platform
// takes, an entry that is no network, and one not in canonical form, with
// the spelling to use.
func TestAccManagedClusterAPIFirewallRefusedAtValidation(t *testing.T) {
	fake := newLanesFake(t)
	tooMany := make([]string, 0, managedAPIFirewallMaximumNetworks+1)
	for index := 0; index <= managedAPIFirewallMaximumNetworks; index++ {
		tooMany = append(tooMany, fmt.Sprintf(`"203.0.113.%d/32"`, index))
	}
	ankraCloud := func(options, apiFirewall string) string {
		return fake.providerBlock() + fmt.Sprintf(`
resource "ankra_managed_cluster" "cloud" {
  provider_name    = "ankracloud_k8s"
  name             = "tf-cloud"
  location         = "se-sto1"
  provider_options = %s
  node_pools       = { default = { size = "c2-4g", node_count = 1 } }
  %s
}
`, options, apiFirewall)
	}
	onDOKS := fake.providerBlock() + `
resource "ankra_managed_cluster" "doks" {
  provider_name = "doks"
  name          = "tf-doks"
  credential_id = "cred-1"
  location      = "fra1"
  node_pools    = { default = { size = "s-2vcpu-4gb" } }
  api_firewall  = { enabled = true }
}
`
	refused := func(config, pattern string) resource.TestStep {
		return resource.TestStep{Config: config, PlanOnly: true, ExpectError: regexp.MustCompile(pattern)}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			refused(onDOKS, `api_firewall on another provider`),
			refused(ankraCloud(`jsonencode({ dev_cluster = true })`, `api_firewall = { enabled = true }`), `api_firewall with dev_cluster`),
			refused(ankraCloud(`jsonencode({ api_firewall = { enabled = true } })`, ""), `api_firewall in provider_options`),
			refused(ankraCloud(`null`, `api_firewall = { enabled = true, allowed_networks = [`+strings.Join(tooMany, ", ")+`] }`), `Too many networks`),
			refused(ankraCloud(`null`, `api_firewall = { enabled = true, allowed_networks = ["not-a-network"] }`), `Invalid network`),
			refused(ankraCloud(`null`, `api_firewall = { enabled = true, allowed_networks = ["203.0.113.7"] }`),
				`(?s)Network not in canonical form.*"203\.0\.113\.7/32"`),
			refused(ankraCloud(`null`, `api_firewall = { allowed_networks = ["203.0.113.0/24"] }`), `"enabled"\s+is\s+required`),
		},
	})
}

// TestManagedClusterAPIFirewallSchema pins the attribute's shape: optional
// and not computed, so removing the block plans its removal, and with no plan
// modifier but the one that warns, so no change to it can replace the
// cluster.
func TestManagedClusterAPIFirewallSchema(t *testing.T) {
	var response frameworkresource.SchemaResponse
	NewManagedClusterResource().Schema(context.Background(), frameworkresource.SchemaRequest{}, &response)
	apiFirewall, isNested := response.Schema.Attributes["api_firewall"].(schema.SingleNestedAttribute)
	if !isNested {
		t.Fatalf("api_firewall is %T, want a single nested attribute", response.Schema.Attributes["api_firewall"])
	}
	if !apiFirewall.Optional || apiFirewall.Computed || apiFirewall.Required {
		t.Errorf("api_firewall must be optional only: %+v", apiFirewall)
	}
	if len(apiFirewall.PlanModifiers) != 1 || apiFirewall.PlanModifiers[0] != (managedAPIFirewallOpeningModifier{}) {
		t.Errorf("api_firewall must carry only the modifier that warns: %+v", apiFirewall.PlanModifiers)
	}
	enabled, isBool := apiFirewall.Attributes["enabled"].(schema.BoolAttribute)
	if !isBool || !enabled.Required {
		t.Errorf("enabled must be a required bool: %+v", apiFirewall.Attributes["enabled"])
	}
	networks, isSet := apiFirewall.Attributes["allowed_networks"].(schema.SetAttribute)
	if !isSet || !networks.Optional || networks.Computed || networks.ElementType != types.StringType || len(networks.PlanModifiers) != 0 {
		t.Errorf("allowed_networks must be an optional set of strings with no plan modifier: %+v", apiFirewall.Attributes["allowed_networks"])
	}
}

func managedAPIFirewallTestObject(enabled types.Bool, networks types.Set) types.Object {
	return types.ObjectValueMust(
		map[string]attr.Type{"enabled": types.BoolType, "allowed_networks": types.SetType{ElemType: types.StringType}},
		map[string]attr.Value{"enabled": enabled, "allowed_networks": networks})
}

// TestManagedAPIFirewallOpeningModifier pins that the plan warns when an
// enabled firewall is turned off, by a removed block or by enabled = false,
// and only then, and that no api_firewall change asks for a replacement.
func TestManagedAPIFirewallOpeningModifier(t *testing.T) {
	networks := managedAPIFirewallTestSet("203.0.113.0/24")
	on := managedAPIFirewallTestObject(types.BoolValue(true), networks)
	off := managedAPIFirewallTestObject(types.BoolValue(false), networks)
	notKnownYet := managedAPIFirewallTestObject(types.BoolUnknown(), networks)
	noBlock := types.ObjectNull(on.AttributeTypes(context.Background()))
	existing, absent := tftypes.NewValue(tftypes.String, "recorded"), tftypes.NewValue(tftypes.String, nil)
	cases := []struct {
		name         string
		state, plan  tftypes.Value
		recorded     types.Object
		planned      types.Object
		wantWarnings int
	}{
		{"block removed", existing, existing, on, noBlock, 1},
		{"enabled set to false", existing, existing, on, off, 1},
		{"networks changed", existing, existing, on, managedAPIFirewallTestObject(types.BoolValue(true), managedAPIFirewallTestSet()), 0},
		{"turned on", existing, existing, noBlock, on, 0},
		{"off stays off", existing, existing, off, noBlock, 0},
		{"no block on either side", existing, existing, noBlock, noBlock, 0},
		{"enabled not known until apply", existing, existing, on, notKnownYet, 0},
		{"block not known until apply", existing, existing, on, types.ObjectUnknown(on.AttributeTypes(context.Background())), 0},
		{"create", absent, existing, noBlock, on, 0},
		{"destroy", existing, absent, on, noBlock, 0},
	}
	for _, testCase := range cases {
		var response planmodifier.ObjectResponse
		managedAPIFirewallOpeningModifier{}.PlanModifyObject(context.Background(), planmodifier.ObjectRequest{
			Path:  path.Root("api_firewall"),
			State: tfsdk.State{Raw: testCase.state}, Plan: tfsdk.Plan{Raw: testCase.plan},
			StateValue: testCase.recorded, PlanValue: testCase.planned,
		}, &response)
		if response.Diagnostics.HasError() || response.Diagnostics.WarningsCount() != testCase.wantWarnings {
			t.Errorf("%s: got %v, want %d warnings", testCase.name, response.Diagnostics, testCase.wantWarnings)
		}
		if response.RequiresReplace {
			t.Errorf("%s: an api_firewall change must never replace the cluster", testCase.name)
		}
	}
}

func TestManagedAPIFirewallCanonicalNetwork(t *testing.T) {
	cases := []struct {
		entry     string
		canonical string
		isNetwork bool
	}{
		{"203.0.113.0/24", "203.0.113.0/24", true},
		{"203.0.113.7", "203.0.113.7/32", true},
		{"203.0.113.7/24", "203.0.113.0/24", true},
		{"2001:db8::/48", "2001:db8::/48", true},
		{"2001:db8::1", "2001:db8::1/128", true},
		{"2001:DB8:0:0::/48", "2001:db8::/48", true},
		{"2001:db8::1/48", "2001:db8::/48", true},
		{"0.0.0.0/0", "0.0.0.0/0", true},
		{"", "", false},
		{"not-a-network", "", false},
		{"203.0.113.0/33", "", false},
		{"203.0.113.256", "", false},
		{" 203.0.113.0/24", "", false},
		{"fe80::1%eth0", "", false},
	}
	for _, testCase := range cases {
		canonical, isNetwork := managedAPIFirewallCanonicalNetwork(testCase.entry)
		if canonical != testCase.canonical || isNetwork != testCase.isNetwork {
			t.Errorf("%q: got (%q, %t), want (%q, %t)", testCase.entry, canonical, isNetwork, testCase.canonical, testCase.isNetwork)
		}
	}
}

func managedAPIFirewallTestSet(networks ...string) types.Set {
	elements := make([]attr.Value, 0, len(networks))
	for _, network := range networks {
		elements = append(elements, types.StringValue(network))
	}
	return types.SetValueMust(types.StringType, elements)
}

func TestManagedAPIFirewallNetworksValidator(t *testing.T) {
	atTheLimit := make([]string, 0, managedAPIFirewallMaximumNetworks+1)
	for index := 0; index < managedAPIFirewallMaximumNetworks; index++ {
		atTheLimit = append(atTheLimit, fmt.Sprintf("203.0.113.%d/32", index))
	}
	overTheLimit := append(append([]string{}, atTheLimit...), "198.51.100.0/24")
	unknownElement := types.SetValueMust(types.StringType, []attr.Value{types.StringUnknown(), types.StringValue("203.0.113.0/24")})
	cases := []struct {
		name    string
		value   types.Set
		summary string
		detail  string
	}{
		{"null", types.SetNull(types.StringType), "", ""},
		{"unknown", types.SetUnknown(types.StringType), "", ""},
		{"empty", managedAPIFirewallTestSet(), "", ""},
		{"unknown element", unknownElement, "", ""},
		{"canonical IPv4 and IPv6", managedAPIFirewallTestSet("203.0.113.0/24", "2001:db8::/48", "198.51.100.7/32"), "", ""},
		{"at the limit", managedAPIFirewallTestSet(atTheLimit...), "", ""},
		{"over the limit", managedAPIFirewallTestSet(overTheLimit...), "Too many networks", "at most 32 networks; this configuration sets 33"},
		{"single address", managedAPIFirewallTestSet("203.0.113.7"), "Network not in canonical form", `"203.0.113.7" is stored by the platform as "203.0.113.7/32"`},
		{"host bits", managedAPIFirewallTestSet("203.0.113.7/24"), "Network not in canonical form", `as "203.0.113.0/24"`},
		{"upper-case IPv6", managedAPIFirewallTestSet("2001:DB8::/48"), "Network not in canonical form", `as "2001:db8::/48"`},
		{"no network", managedAPIFirewallTestSet("example.com"), "Invalid network", `"example.com" is not an IPv4 or IPv6 address or CIDR`},
	}
	for _, testCase := range cases {
		var response validator.SetResponse
		managedAPIFirewallNetworksValidator{}.ValidateSet(context.Background(),
			validator.SetRequest{Path: path.Root("api_firewall").AtName("allowed_networks"), ConfigValue: testCase.value}, &response)
		if testCase.summary == "" {
			if response.Diagnostics.HasError() {
				t.Errorf("%s: unexpected error %v", testCase.name, response.Diagnostics)
			}
			continue
		}
		if response.Diagnostics.ErrorsCount() != 1 {
			t.Errorf("%s: want one error, got %v", testCase.name, response.Diagnostics)
			continue
		}
		if got := response.Diagnostics[0]; got.Summary() != testCase.summary || !strings.Contains(got.Detail(), testCase.detail) {
			t.Errorf("%s: got %q: %q", testCase.name, got.Summary(), got.Detail())
		}
	}
}

func TestValidateManagedAPIFirewall(t *testing.T) {
	configured := managedAPIFirewallTestObject(types.BoolValue(true), types.SetNull(types.StringType))
	absent := types.ObjectNull(configured.AttributeTypes(context.Background()))
	unknown := types.ObjectUnknown(configured.AttributeTypes(context.Background()))
	cases := []struct {
		name        string
		provider    types.String
		options     map[string]any
		apiFirewall types.Object
		summaries   []string
	}{
		{"ankra cloud", types.StringValue("ankracloud_k8s"), map[string]any{"control_plane": "production"}, configured, nil},
		{"no block on another provider", types.StringValue("doks"), map[string]any{}, absent, nil},
		{"another provider", types.StringValue("doks"), map[string]any{}, configured, []string{"api_firewall on another provider"}},
		{"provider not known yet", types.StringUnknown(), map[string]any{}, configured, nil},
		{"block not known yet", types.StringValue("doks"), map[string]any{"dev_cluster": true}, unknown, nil},
		{"dev cluster", types.StringValue("ankracloud_k8s"), map[string]any{"dev_cluster": true}, configured, []string{"api_firewall with dev_cluster"}},
		{"dev cluster without a block", types.StringValue("ankracloud_k8s"), map[string]any{"dev_cluster": true}, absent, nil},
		{"dev_cluster false", types.StringValue("ankracloud_k8s"), map[string]any{"dev_cluster": false}, configured, nil},
		{"inside provider_options", types.StringValue("ankracloud_k8s"), map[string]any{"api_firewall": map[string]any{"enabled": true}}, absent,
			[]string{"api_firewall in provider_options"}},
		{"another provider's own option of that name", types.StringValue("aks"), map[string]any{"api_firewall": true}, absent, nil},
	}
	for _, testCase := range cases {
		var diagnostics diag.Diagnostics
		validateManagedAPIFirewall(testCase.provider, testCase.options, testCase.apiFirewall, &diagnostics)
		var summaries []string
		for _, diagnostic := range diagnostics {
			summaries = append(summaries, diagnostic.Summary())
		}
		if !reflect.DeepEqual(summaries, testCase.summaries) {
			t.Errorf("%s: got %v, want %v", testCase.name, summaries, testCase.summaries)
		}
	}
}

func TestManagedAPIFirewallSetting(t *testing.T) {
	var diagnostics diag.Diagnostics
	if setting := managedAPIFirewallSetting(context.Background(), nil, &diagnostics); setting != nil {
		t.Errorf("no block must be no setting, got %+v", setting)
	}
	cases := []struct {
		name  string
		model managedAPIFirewallModel
		want  client.ManagedAPIFirewall
	}{
		{"networks are sorted", managedAPIFirewallModel{Enabled: types.BoolValue(true), AllowedNetworks: managedAPIFirewallTestSet("203.0.113.0/24", "2001:db8::/48")},
			client.ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{"2001:db8::/48", "203.0.113.0/24"}}},
		{"unset networks are an empty list", managedAPIFirewallModel{Enabled: types.BoolValue(true), AllowedNetworks: types.SetNull(types.StringType)},
			client.ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{}}},
		{"off keeps its networks", managedAPIFirewallModel{Enabled: types.BoolValue(false), AllowedNetworks: managedAPIFirewallTestSet("203.0.113.0/24")},
			client.ManagedAPIFirewall{Enabled: false, AllowedNetworks: []string{"203.0.113.0/24"}}},
	}
	for _, testCase := range cases {
		setting := managedAPIFirewallSetting(context.Background(), &testCase.model, &diagnostics)
		if setting == nil || !reflect.DeepEqual(*setting, testCase.want) {
			t.Errorf("%s: got %+v, want %+v", testCase.name, setting, testCase.want)
		}
	}
	if diagnostics.HasError() {
		t.Errorf("unexpected diagnostics: %v", diagnostics)
	}
}

func TestRefreshedManagedAPIFirewall(t *testing.T) {
	model := func(isEnabled bool, networks types.Set) *managedAPIFirewallModel {
		return &managedAPIFirewallModel{Enabled: types.BoolValue(isEnabled), AllowedNetworks: networks}
	}
	unsetNetworks := types.SetNull(types.StringType)
	cases := []struct {
		name     string
		recorded *managedAPIFirewallModel
		reported *client.ManagedAPIFirewall
		want     *managedAPIFirewallModel
	}{
		{"not reported keeps no block", nil, nil, nil},
		{"not reported keeps the recorded firewall", model(true, managedAPIFirewallTestSet("203.0.113.0/24")), nil,
			model(true, managedAPIFirewallTestSet("203.0.113.0/24"))},
		{"off remotely keeps no block", nil, &client.ManagedAPIFirewall{Enabled: false, AllowedNetworks: []string{}}, nil},
		{"off on both sides keeps the recorded networks", model(false, managedAPIFirewallTestSet("203.0.113.0/24")),
			&client.ManagedAPIFirewall{Enabled: false, AllowedNetworks: []string{}}, model(false, managedAPIFirewallTestSet("203.0.113.0/24"))},
		{"turned on outside Terraform", nil, &client.ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{"192.0.2.0/24"}},
			model(true, managedAPIFirewallTestSet("192.0.2.0/24"))},
		{"turned on outside Terraform with no networks", nil, &client.ManagedAPIFirewall{Enabled: true}, model(true, unsetNetworks)},
		{"turned off outside Terraform", model(true, managedAPIFirewallTestSet("203.0.113.0/24")),
			&client.ManagedAPIFirewall{Enabled: false, AllowedNetworks: []string{"203.0.113.0/24"}}, model(false, managedAPIFirewallTestSet("203.0.113.0/24"))},
		{"networks changed outside Terraform", model(true, managedAPIFirewallTestSet("203.0.113.0/24")),
			&client.ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{"192.0.2.0/24", "2001:db8::/48"}},
			model(true, managedAPIFirewallTestSet("192.0.2.0/24", "2001:db8::/48"))},
		{"networks cleared outside Terraform", model(true, managedAPIFirewallTestSet("203.0.113.0/24")),
			&client.ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{}}, model(true, managedAPIFirewallTestSet())},
		{"unset networks stay unset over an empty list", model(true, unsetNetworks),
			&client.ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{}}, model(true, unsetNetworks)},
		{"an empty set stays empty", model(true, managedAPIFirewallTestSet()),
			&client.ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{}}, model(true, managedAPIFirewallTestSet())},
		{"set order does not matter", model(true, managedAPIFirewallTestSet("203.0.113.0/24", "2001:db8::/48")),
			&client.ManagedAPIFirewall{Enabled: true, AllowedNetworks: []string{"2001:db8::/48", "203.0.113.0/24"}},
			model(true, managedAPIFirewallTestSet("203.0.113.0/24", "2001:db8::/48"))},
	}
	for _, testCase := range cases {
		got := refreshedManagedAPIFirewall(testCase.recorded, testCase.reported)
		if !managedAPIFirewallEqual(got, testCase.want) {
			t.Errorf("%s: got %+v, want %+v", testCase.name, got, testCase.want)
		}
	}
}

// managedAPIFirewallStatusServer answers the managed status with the given
// body and counts the requests it served.
func managedAPIFirewallStatusServer(t *testing.T, status int, body string) (*client.Client, *int) {
	t.Helper()
	served := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		served++
		if request.Method != http.MethodGet || request.URL.Path != "/api/v1/clusters/managed/ankracloud_k8s/c-1/status" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(status)
		_, _ = writer.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return client.NewClient(server.URL, "token", "test"), &served
}

func TestWarnUnreportedManagedAPIFirewall(t *testing.T) {
	withBlock := &managedAPIFirewallModel{Enabled: types.BoolValue(true), AllowedNetworks: types.SetNull(types.StringType)}
	cases := []struct {
		name         string
		apiFirewall  *managedAPIFirewallModel
		status       int
		body         string
		wantWarnings int
		wantServed   int
	}{
		{"no block asks nothing", nil, http.StatusOK, `{"status":"running"}`, 0, 0},
		{"reported", withBlock, http.StatusOK, `{"status":"running","api_firewall":{"enabled":true,"allowed_networks":[]}}`, 0, 1},
		{"field absent", withBlock, http.StatusOK, `{"status":"running"}`, 1, 1},
		{"field null", withBlock, http.StatusOK, `{"status":"running","api_firewall":null}`, 1, 1},
		{"status unreadable says nothing", withBlock, http.StatusForbidden, `{"detail":"Forbidden"}`, 0, 1},
	}
	for _, testCase := range cases {
		apiClient, served := managedAPIFirewallStatusServer(t, testCase.status, testCase.body)
		model := managedClusterModel{
			Provider: types.StringValue(client.ManagedProviderAnkraCloudK8s), ClusterID: types.StringValue("c-1"), APIFirewall: testCase.apiFirewall,
		}
		var diagnostics diag.Diagnostics
		warnUnreportedManagedAPIFirewall(context.Background(), apiClient, &model, &diagnostics)
		if diagnostics.HasError() || diagnostics.WarningsCount() != testCase.wantWarnings || *served != testCase.wantServed {
			t.Errorf("%s: got %d warnings over %d requests (%v), want %d over %d",
				testCase.name, diagnostics.WarningsCount(), *served, diagnostics, testCase.wantWarnings, testCase.wantServed)
		}
	}
}

// TestReadManagedStatusAPIFirewall pins the read with and without the field:
// a status that answers api_firewall is recorded, and one that leaves it out
// or cannot be read keeps what was recorded.
func TestReadManagedStatusAPIFirewall(t *testing.T) {
	recorded := &managedAPIFirewallModel{Enabled: types.BoolValue(true), AllowedNetworks: managedAPIFirewallTestSet("203.0.113.0/24")}
	cases := []struct {
		name   string
		status int
		body   string
		want   *managedAPIFirewallModel
	}{
		{"reported", http.StatusOK, `{"status":"running","api_firewall":{"enabled":true,"allowed_networks":["192.0.2.0/24"]}}`,
			&managedAPIFirewallModel{Enabled: types.BoolValue(true), AllowedNetworks: managedAPIFirewallTestSet("192.0.2.0/24")}},
		{"field absent", http.StatusOK, `{"status":"running"}`, recorded},
		{"field null", http.StatusOK, `{"status":"running","api_firewall":null}`, recorded},
		{"status unreadable", http.StatusForbidden, `{"detail":"Forbidden"}`, recorded},
	}
	for _, testCase := range cases {
		apiClient, _ := managedAPIFirewallStatusServer(t, testCase.status, testCase.body)
		model := managedClusterModel{
			Provider: types.StringValue(client.ManagedProviderAnkraCloudK8s), ClusterID: types.StringValue("c-1"), APIFirewall: recorded,
		}
		readManagedStatus(context.Background(), apiClient, &model)
		if !managedAPIFirewallEqual(model.APIFirewall, testCase.want) {
			t.Errorf("%s: got %+v, want %+v", testCase.name, model.APIFirewall, testCase.want)
		}
	}
	other := managedClusterModel{Provider: types.StringValue(client.ManagedProviderDOKS), ClusterID: types.StringValue("c-1")}
	readManagedStatus(context.Background(), nil, &other)
	if other.APIFirewall != nil {
		t.Errorf("another provider has no API firewall, got %+v", other.APIFirewall)
	}
}
