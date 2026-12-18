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

type managedAPIFirewallModel struct {
	Enabled         types.Bool `tfsdk:"enabled"`
	AllowedNetworks types.Set  `tfsdk:"allowed_networks"`
}

func managedAPIFirewallAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: "For `ankracloud_k8s`, the firewall in front of the cluster's Kubernetes API endpoint. With " +
			"`enabled = true` the endpoint accepts connections only from `allowed_networks`, the cluster's own nodes and " +
			"Ankra. It changes in place and never replaces the cluster, and each change replaces the whole setting. " +
			"Removing the block turns the firewall off, which opens the endpoint to every address, and the plan warns " +
			"about it. It is read back on every refresh, so a firewall changed outside Terraform shows as drift: one " +
			"turned on elsewhere is turned off again by a configuration without the block. A platform that does not " +
			"report the firewall leaves the recorded value as it is. It cannot be combined with `dev_cluster` in " +
			"`provider_options`, " +
			"and it is set here, never inside `provider_options`. Needs an Ankra platform that offers the API firewall: " +
			"on an older one a create warns that the firewall was not reported, and a change fails the apply and changes " +
			"nothing.",
		Optional:      true,
		PlanModifiers: []planmodifier.Object{managedAPIFirewallOpeningModifier{}},
		Attributes: map[string]schema.Attribute{
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the endpoint is restricted. `false` opens it to every address. `true` with no " +
					"`allowed_networks` leaves it reachable only by the cluster's own nodes and Ankra.",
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

// managedAPIFirewallOpeningModifier warns at plan time when an apply turns an
// enabled API firewall off, by removing the block or by enabled = false. It
// never asks for a replacement: every api_firewall change is applied in place
// by Update.
type managedAPIFirewallOpeningModifier struct{}

func (managedAPIFirewallOpeningModifier) Description(_ context.Context) string {
	return "Warns when the API firewall is turned off. A change to api_firewall never replaces the cluster."
}

func (modifier managedAPIFirewallOpeningModifier) MarkdownDescription(ctx context.Context) string {
	return modifier.Description(ctx)
}

func (managedAPIFirewallOpeningModifier) PlanModifyObject(_ context.Context, request planmodifier.ObjectRequest, response *planmodifier.ObjectResponse) {
	if request.State.Raw.IsNull() || request.Plan.Raw.IsNull() || request.PlanValue.IsUnknown() {
		return
	}
	recordedEnabled, plannedEnabled := managedAPIFirewallEnabled(request.StateValue), managedAPIFirewallEnabled(request.PlanValue)
	if !recordedEnabled.ValueBool() || plannedEnabled.IsUnknown() || plannedEnabled.ValueBool() {
		return
	}
	response.Diagnostics.AddAttributeWarning(request.Path, "API firewall will be turned off",
		"This apply turns the cluster's API firewall off in place, so its Kubernetes API endpoint accepts connections "+
			"from every address. The firewall is on now, as configured earlier or as turned on outside Terraform. To keep "+
			"it, set api_firewall with enabled = true and the networks to allow.")
}

// managedAPIFirewallEnabled is the enabled member of an api_firewall object;
// no block reads as false.
func managedAPIFirewallEnabled(apiFirewall types.Object) types.Bool {
	if apiFirewall.IsNull() || apiFirewall.IsUnknown() {
		return types.BoolValue(false)
	}
	enabled, isBool := apiFirewall.Attributes()["enabled"].(types.Bool)
	if !isBool || enabled.IsNull() {
		return types.BoolValue(false)
	}
	return enabled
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

// managedAPIFirewallSetting is the setting the model asks for, with the
// networks sorted so a request body does not depend on set order. No block
// is nil.
func managedAPIFirewallSetting(ctx context.Context, model *managedAPIFirewallModel, diagnostics *diag.Diagnostics) *client.ManagedAPIFirewall {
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

func managedAPIFirewallEqual(left, right *managedAPIFirewallModel) bool {
	if left == nil || right == nil {
		return left == right
	}
	return left.Enabled.Equal(right.Enabled) && left.AllowedNetworks.Equal(right.AllowedNetworks)
}

// refreshedManagedAPIFirewall is the api_firewall a read records. A platform
// that does not report the firewall keeps the recorded value. So does a
// firewall that is off on both sides: no block and enabled = false both mean
// an endpoint open to every address, whatever networks are stored beside it.
// Anything else records what the platform reports; an empty list is recorded
// as it was written, null or empty.
func refreshedManagedAPIFirewall(recorded *managedAPIFirewallModel, reported *client.ManagedAPIFirewall) *managedAPIFirewallModel {
	if reported == nil {
		return recorded
	}
	isRecordedEnabled := recorded != nil && recorded.Enabled.ValueBool()
	if !isRecordedEnabled && !reported.Enabled {
		return recorded
	}
	networks := types.SetNull(types.StringType)
	if len(reported.AllowedNetworks) > 0 || (recorded != nil && !recorded.AllowedNetworks.IsNull()) {
		networks = clusterSettingsSetFromStrings(reported.AllowedNetworks)
	}
	return &managedAPIFirewallModel{Enabled: types.BoolValue(reported.Enabled), AllowedNetworks: networks}
}

// changeManagedAPIFirewall applies an api_firewall change to an existing
// Ankra Cloud Kubernetes cluster and reports whether it succeeded. The
// platform replaces the whole setting before it answers, so there is nothing
// to wait for. A removed block turns the firewall off and clears its
// networks.
func changeManagedAPIFirewall(ctx context.Context, apiClient *client.Client, provider, clusterID string, recorded, planned *managedAPIFirewallModel, diagnostics *diag.Diagnostics) bool {
	if provider != client.ManagedProviderAnkraCloudK8s || managedAPIFirewallEqual(recorded, planned) {
		return true
	}
	setting := managedAPIFirewallSetting(ctx, planned, diagnostics)
	if diagnostics.HasError() {
		return false
	}
	if setting == nil {
		setting = &client.ManagedAPIFirewall{}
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

// warnUnreportedManagedAPIFirewall warns, after a create that asked for an
// API firewall, when the platform does not report one for the new cluster:
// such a platform predates the firewall and ignored the request, so the
// endpoint is open while the state says otherwise. A status that cannot be
// read says nothing either way.
func warnUnreportedManagedAPIFirewall(ctx context.Context, apiClient *client.Client, model *managedClusterModel, diagnostics *diag.Diagnostics) {
	if model.APIFirewall == nil {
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
