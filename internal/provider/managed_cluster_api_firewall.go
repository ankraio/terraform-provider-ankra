// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

// managedAPIFirewallOptionKey is the member of the ankracloud_k8s option
// object that carries the API firewall on create. The api_firewall attribute
// owns it, so provider_options must not name it.
const managedAPIFirewallOptionKey = "api_firewall"

// managedAPIFirewallMaximumNetworks is the platform's bound on
// allowed_networks.
const managedAPIFirewallMaximumNetworks = 32

var managedAPIFirewallAttributeTypes = map[string]attr.Type{
	"enabled":          types.BoolType,
	"allowed_networks": types.SetType{ElemType: types.StringType},
}

type managedAPIFirewallModel struct {
	Enabled         types.Bool
	AllowedNetworks types.Set
}

// managedAPIFirewallObject is the api_firewall value of a model; no firewall
// is null.
func managedAPIFirewallObject(model *managedAPIFirewallModel) types.Object {
	if model == nil {
		return types.ObjectNull(managedAPIFirewallAttributeTypes)
	}
	return types.ObjectValueMust(managedAPIFirewallAttributeTypes, map[string]attr.Value{
		"enabled": model.Enabled, "allowed_networks": model.AllowedNetworks,
	})
}

// managedAPIFirewallFromObject is the model of an api_firewall value; null
// and unknown are nil.
func managedAPIFirewallFromObject(apiFirewall types.Object) *managedAPIFirewallModel {
	if apiFirewall.IsNull() || apiFirewall.IsUnknown() {
		return nil
	}
	attributes := apiFirewall.Attributes()
	enabled, isBool := attributes["enabled"].(types.Bool)
	if !isBool {
		enabled = types.BoolNull()
	}
	networks, isSet := attributes["allowed_networks"].(types.Set)
	if !isSet {
		networks = types.SetNull(types.StringType)
	}
	return &managedAPIFirewallModel{Enabled: enabled, AllowedNetworks: networks}
}

func managedAPIFirewallAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: "For `ankracloud_k8s`, the firewall in front of the cluster's Kubernetes API endpoint. With " +
			"`enabled = true` the endpoint accepts connections only from `allowed_networks`, the cluster's own nodes and " +
			"Ankra. It changes in place and never replaces the cluster, and each change replaces the whole setting. " +
			"Without the block Terraform does not manage the firewall: a create sends none, nothing is ever changed, and " +
			"the attribute shows what the platform reports, so a firewall turned on elsewhere stays on. Remove the block " +
			"to stop managing the firewall, which leaves it as it is; set `enabled = false` to open the endpoint to every " +
			"address. With the block, a firewall changed outside Terraform shows as drift. A platform that does not " +
			"report the firewall leaves the recorded value as it is. It cannot be combined with `dev_cluster` in " +
			"`provider_options`, and it is set here, never inside `provider_options`. Needs an Ankra platform that offers " +
			"the API firewall: on an older one a create warns that the firewall was not reported, and a change fails the " +
			"apply and changes nothing.",
		Optional:      true,
		Computed:      true,
		PlanModifiers: []planmodifier.Object{managedAPIFirewallModifier{}},
		Attributes: map[string]schema.Attribute{
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the endpoint is restricted. `false` opens it to every address, and the plan " +
					"warns when that turns an enabled firewall off. `true` with no `allowed_networks` leaves it reachable " +
					"only by the cluster's own nodes and Ankra.",
				Required: true,
			},
			"allowed_networks": schema.SetAttribute{
				MarkdownDescription: fmt.Sprintf("IPv4 or IPv6 networks allowed to reach the endpoint, at most %d, written in "+
					"canonical CIDR form, which is how the platform stores them: `203.0.113.7/32` or `2001:db8::1/128` for one "+
					"address, host bits zero (`203.0.113.0/24`), IPv6 in its shortest lower-case spelling. An entry written "+
					"another way is refused at plan time with the spelling to use, so the plan stays empty. The platform "+
					"refuses private ranges. While `enabled` is `false` the networks have no effect and are not compared "+
					"with what the platform stores.", managedAPIFirewallMaximumNetworks),
				Optional:    true,
				ElementType: types.StringType,
				Validators:  []validator.Set{managedAPIFirewallNetworksValidator{}},
			},
		},
	}
}

// managedAPIFirewallModifier plans api_firewall. Without a block in the
// configuration Terraform does not manage the firewall, so the plan keeps
// what the last read recorded and Update sends nothing. With a block, it
// warns when enabled = false turns an enabled firewall off. It never asks
// for a replacement: every api_firewall change is applied in place by
// Update.
type managedAPIFirewallModifier struct{}

func (managedAPIFirewallModifier) Description(_ context.Context) string {
	return "Without an api_firewall block the firewall is left as the platform reports it. A change to api_firewall never replaces the cluster."
}

func (modifier managedAPIFirewallModifier) MarkdownDescription(ctx context.Context) string {
	return modifier.Description(ctx)
}

func (managedAPIFirewallModifier) PlanModifyObject(_ context.Context, request planmodifier.ObjectRequest, response *planmodifier.ObjectResponse) {
	if request.State.Raw.IsNull() || request.Plan.Raw.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	if request.ConfigValue.IsNull() {
		response.PlanValue = request.StateValue
		return
	}
	recordedEnabled, plannedEnabled := managedAPIFirewallEnabled(request.StateValue), managedAPIFirewallEnabled(request.PlanValue)
	if !recordedEnabled.ValueBool() || plannedEnabled.IsUnknown() || plannedEnabled.ValueBool() {
		return
	}
	response.Diagnostics.AddAttributeWarning(request.Path, "API firewall will be turned off",
		"This apply turns the cluster's API firewall off in place, so its Kubernetes API endpoint accepts connections "+
			"from every address. To stop managing the firewall and leave it on, remove the api_firewall block instead.")
}

// managedAPIFirewallEnabled is the enabled member of an api_firewall object;
// no firewall reads as false.
func managedAPIFirewallEnabled(apiFirewall types.Object) types.Bool {
	model := managedAPIFirewallFromObject(apiFirewall)
	if model == nil || model.Enabled.IsNull() {
		return types.BoolValue(false)
	}
	return model.Enabled
}

// managedAPIFirewallCanonicalNetwork answers the canonical CIDR form the
// platform stores an entry in: a single address as /32 or /128, host bits
// cleared. It reports false for an entry that is neither an address nor a
// CIDR.
func managedAPIFirewallCanonicalNetwork(entry string) (string, bool) {
	if prefix, parseError := netip.ParsePrefix(entry); parseError == nil {
		return prefix.Masked().String(), true
	}
	address, parseError := netip.ParseAddr(entry)
	if parseError != nil || address.Zone() != "" {
		return "", false
	}
	return netip.PrefixFrom(address, address.BitLen()).String(), true
}

// managedAPIFirewallNetworksValidator refuses at plan time more networks
// than the platform takes, an entry that is no address or CIDR, and one the
// platform would store in another spelling, which would otherwise plan a
// change on every run.
type managedAPIFirewallNetworksValidator struct{}

func (managedAPIFirewallNetworksValidator) Description(_ context.Context) string {
	return fmt.Sprintf("at most %d IPv4 or IPv6 networks in canonical CIDR form", managedAPIFirewallMaximumNetworks)
}

func (networksValidator managedAPIFirewallNetworksValidator) MarkdownDescription(ctx context.Context) string {
	return networksValidator.Description(ctx)
}

func (managedAPIFirewallNetworksValidator) ValidateSet(_ context.Context, request validator.SetRequest, response *validator.SetResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	elements := request.ConfigValue.Elements()
	if len(elements) > managedAPIFirewallMaximumNetworks {
		response.Diagnostics.AddAttributeError(request.Path, "Too many networks",
			fmt.Sprintf("The API firewall holds at most %d networks; this configuration sets %d.", managedAPIFirewallMaximumNetworks, len(elements)))
	}
	for _, element := range elements {
		value, isString := element.(types.String)
		if !isString || value.IsNull() || value.IsUnknown() {
			continue
		}
		entry := value.ValueString()
		canonical, isNetwork := managedAPIFirewallCanonicalNetwork(entry)
		switch {
		case !isNetwork:
			response.Diagnostics.AddAttributeError(request.Path, "Invalid network",
				fmt.Sprintf("Entry %q is not an IPv4 or IPv6 address or CIDR.", entry))
		case canonical != entry:
			response.Diagnostics.AddAttributeError(request.Path, "Network not in canonical form",
				fmt.Sprintf("Entry %q is stored by the platform as %q; write it that way so the plan stays empty.", entry, canonical))
		}
	}
}

// validateManagedAPIFirewall refuses an api_firewall the platform would
// refuse or ignore: on a provider other than ankracloud_k8s, on a dev
// cluster, or written inside provider_options, where a change to it would
// replace the cluster.
func validateManagedAPIFirewall(provider types.String, options map[string]any, apiFirewall types.Object, diagnostics *diag.Diagnostics) {
	isAnkraCloud := provider.ValueString() == client.ManagedProviderAnkraCloudK8s
	isProviderKnown := !provider.IsNull() && !provider.IsUnknown()
	if _, isInOptions := options[managedAPIFirewallOptionKey]; isInOptions && isProviderKnown && isAnkraCloud {
		diagnostics.AddAttributeError(path.Root("provider_options"), "api_firewall in provider_options",
			"Set the API firewall with the api_firewall attribute of this resource, which changes in place. Inside "+
				"provider_options every change to it would replace the cluster.")
	}
	if apiFirewall.IsNull() || apiFirewall.IsUnknown() {
		return
	}
	if isProviderKnown && !isAnkraCloud {
		diagnostics.AddAttributeError(path.Root("api_firewall"), "api_firewall on another provider",
			fmt.Sprintf("Only %q clusters have an API firewall; provider %q has none. Remove api_firewall.",
				client.ManagedProviderAnkraCloudK8s, provider.ValueString()))
	}
	if isDevCluster, _ := options[managedDevClusterOptionKey].(bool); isDevCluster {
		diagnostics.AddAttributeError(path.Root("api_firewall"), "api_firewall with dev_cluster",
			"A dev cluster has no API firewall; remove api_firewall or dev_cluster.")
	}
}

// managedAPIFirewallSetting is the setting an api_firewall value asks for,
// with the networks sorted so a request body does not depend on set order.
// A null or unknown value asks for nothing and is nil.
func managedAPIFirewallSetting(ctx context.Context, apiFirewall types.Object, diagnostics *diag.Diagnostics) *client.ManagedAPIFirewall {
	model := managedAPIFirewallFromObject(apiFirewall)
	if model == nil {
		return nil
	}
	networks := []string{}
	if !model.AllowedNetworks.IsNull() && !model.AllowedNetworks.IsUnknown() {
		diagnostics.Append(model.AllowedNetworks.ElementsAs(ctx, &networks, false)...)
	}
	slices.Sort(networks)
	return &client.ManagedAPIFirewall{Enabled: model.Enabled.ValueBool(), AllowedNetworks: networks}
}

// refreshedManagedAPIFirewall is the api_firewall a read records. A platform
// that does not report the firewall keeps the recorded value. So does a
// firewall recorded off that is still off: its networks have no effect, so
// what the platform stores beside it is not compared. Anything else records
// what the platform reports; an empty list is recorded as it was written,
// null or empty.
func refreshedManagedAPIFirewall(recorded *managedAPIFirewallModel, reported *client.ManagedAPIFirewall) *managedAPIFirewallModel {
	if reported == nil {
		return recorded
	}
	if recorded != nil && !recorded.Enabled.ValueBool() && !reported.Enabled {
		return recorded
	}
	networks := types.SetNull(types.StringType)
	if len(reported.AllowedNetworks) > 0 || (recorded != nil && !recorded.AllowedNetworks.IsNull()) {
		networks = clusterSettingsSetFromStrings(reported.AllowedNetworks)
	}
	return &managedAPIFirewallModel{Enabled: types.BoolValue(reported.Enabled), AllowedNetworks: networks}
}

// changeManagedAPIFirewall applies an api_firewall change to an existing
// Ankra Cloud Kubernetes cluster and reports whether it succeeded. The plan
// differs from the record only when the configuration has the block, so a
// firewall Terraform does not manage is never written. The platform replaces
// the whole setting before it answers, so there is nothing to wait for.
func changeManagedAPIFirewall(ctx context.Context, apiClient *client.Client, provider, clusterID string, recorded, planned types.Object, diagnostics *diag.Diagnostics) bool {
	if provider != client.ManagedProviderAnkraCloudK8s || planned.Equal(recorded) {
		return true
	}
	setting := managedAPIFirewallSetting(ctx, planned, diagnostics)
	if diagnostics.HasError() {
		return false
	}
	if setting == nil {
		return true
	}
	if _, changeError := apiClient.SetManagedAPIFirewall(ctx, provider, clusterID, *setting); changeError != nil {
		diagnostics.AddAttributeError(path.Root("api_firewall"), "Unable to change the API firewall",
			apiFirewallChangeFailure(ctx, apiClient, clusterID, changeError))
		return false
	}
	return true
}

// apiFirewallChangeFailure explains a refused API firewall change. A 404 or
// 405 from a cluster that is still listed means the platform has no API
// firewall route yet.
func apiFirewallChangeFailure(ctx context.Context, apiClient *client.Client, clusterID string, changeError error) string {
	var apiError *client.APIError
	if !errors.As(changeError, &apiError) || (apiError.StatusCode != http.StatusNotFound && apiError.StatusCode != http.StatusMethodNotAllowed) {
		return changeError.Error()
	}
	cluster, readError := apiClient.GetClusterByID(ctx, clusterID)
	if readError == nil && cluster == nil {
		return fmt.Sprintf("Cluster %s no longer exists: %s", clusterID, changeError.Error())
	}
	return fmt.Sprintf("This Ankra platform has no API firewall yet (PUT .../api-firewall answered %d). Nothing was changed "+
		"and the cluster was not replaced. Keep the current api_firewall value until the platform offers the firewall.",
		apiError.StatusCode)
}

// warnUnreportedManagedAPIFirewall warns, after a create whose configuration
// asked for an API firewall, when the platform does not report one for the
// new cluster: such a platform predates the firewall and ignored the request,
// so the endpoint is open while the state says otherwise. A create that asked
// for none, and a status that cannot be read, say nothing either way.
func warnUnreportedManagedAPIFirewall(ctx context.Context, apiClient *client.Client, model *managedClusterModel, diagnostics *diag.Diagnostics) {
	if model.APIFirewall.IsNull() || model.APIFirewall.IsUnknown() {
		return
	}
	status, statusError := apiClient.GetManagedClusterStatus(ctx, model.Provider.ValueString(), model.ClusterID.ValueString())
	if statusError != nil || status.APIFirewall != nil {
		return
	}
	diagnostics.AddAttributeWarning(path.Root("api_firewall"), "API firewall not reported by the platform",
		fmt.Sprintf("Cluster %s was created, but this Ankra platform does not report an API firewall for it, so it most "+
			"likely predates the firewall and ignored api_firewall. Until the platform reports the firewall, treat the "+
			"cluster's Kubernetes API endpoint as open to every address.", model.ClusterID.ValueString()))
}
