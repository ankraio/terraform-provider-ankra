// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ resource.Resource                   = (*clusterBastionAllowedIPsResource)(nil)
	_ resource.ResourceWithConfigure      = (*clusterBastionAllowedIPsResource)(nil)
	_ resource.ResourceWithImportState    = (*clusterBastionAllowedIPsResource)(nil)
	_ resource.ResourceWithValidateConfig = (*clusterBastionAllowedIPsResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*clusterBastionAllowedIPsResource)(nil)
)

// clusterBastionAllowedIPsMaximum is the platform's bound on the list: every
// entry becomes a firewall source on the bastion.
const clusterBastionAllowedIPsMaximum = 64

type clusterBastionAllowedIPsResource struct {
	configuredClient
}

// defaultBastionAllowedIPsClearTimeout bounds how long destroy waits for the
// operation that clears the list on the bastion.
const defaultBastionAllowedIPsClearTimeout = 10 * time.Minute

// bastionAllowedIPsPollInterval paces that wait; tests shorten it.
var bastionAllowedIPsPollInterval = 10 * time.Second

type clusterBastionAllowedIPsModel struct {
	ID            types.String   `tfsdk:"id"`
	ClusterID     types.String   `tfsdk:"cluster_id"`
	ClusterKind   types.String   `tfsdk:"cluster_kind"`
	CIDRs         types.Set      `tfsdk:"cidrs"`
	SSHRestricted types.Bool     `tfsdk:"ssh_restricted"`
	Timeouts      timeouts.Value `tfsdk:"timeouts"`
}

// NewClusterBastionAllowedIPsResource returns the
// ankra_cluster_bastion_allowed_ips resource.
func NewClusterBastionAllowedIPsResource() resource.Resource {
	return &clusterBastionAllowedIPsResource{}
}

func (allowedIPsResource *clusterBastionAllowedIPsResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_cluster_bastion_allowed_ips"
}

func (allowedIPsResource *clusterBastionAllowedIPsResource) Schema(ctx context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	response.Schema = schema.Schema{
		MarkdownDescription: "The IPv4 sources allowed to reach a cluster's bastion over SSH, on Hetzner, OVHcloud, UpCloud and " +
			"DigitalOcean clusters. The platform's own addresses are always allowed as well. Without this resource (or with an " +
			"empty `cidrs` and no `ssh_restricted`), the bastion accepts SSH from any source, key-only. An empty `cidrs` with " +
			"`ssh_restricted = true` restricts the bastion to the platform and the private networks, with no address of your own. " +
			"The platform applies a change to the bastion in the background, so the apply returns once it is stored. A list or a " +
			"restriction changed outside Terraform shows as drift. Destroying the resource clears the list and lifts the " +
			"restriction, which opens the bastion to every source again, and waits (up to the `delete` timeout, " +
			"default 10 minutes) until the platform has applied that to the bastion, so destroying the cluster in the same run does " +
			"not race it. Declare at most one per cluster. " +
			"Needs an Ankra platform from 2026-10-18 or later. AWS and Ankra Cloud clusters set their list with " +
			"`bastion_allowed_ips` on the cluster resource instead.",
		Attributes: map[string]schema.Attribute{
			"id":         clusterSettingsIDAttribute("The cluster id."),
			"cluster_id": clusterSettingsClusterIDAttribute(),
			"cluster_kind": schema.StringAttribute{
				MarkdownDescription: "Kind of the cluster (`hetzner`, `ovh`, `upcloud` or `digitalocean`), resolved from the platform; it selects the API lane.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"cidrs": schema.SetAttribute{
				MarkdownDescription: fmt.Sprintf("IPv4 CIDRs allowed to reach the bastion over SSH, at most %d, written in canonical form "+
					"(`203.0.113.7/32` for one address, host bits zero). IPv6 and `0.0.0.0/0` are refused; an empty set clears the list, "+
					"which opens the bastion to every source unless `ssh_restricted` is `true`.",
					clusterBastionAllowedIPsMaximum),
				Required:    true,
				ElementType: types.StringType,
				Validators:  []validator.Set{clusterBastionAllowedIPsValidator{}},
			},
			"ssh_restricted": schema.BoolAttribute{
				MarkdownDescription: "Whether the bastion drops SSH from every source other than the platform, the private networks and " +
					"`cidrs`. Set it to `true` with an empty `cidrs` to restrict the bastion to the platform and the private networks, " +
					"with no address of your own. A `cidrs` with entries restricts the bastion on its own, so `false` beside one is " +
					"refused at plan time. Unset, it follows `cidrs`: `true` when `cidrs` has entries, `false` when it is empty, which " +
					"leaves the bastion open. It reads back what the platform stores, so a bastion opened or restricted outside " +
					"Terraform shows as drift. Setting it to `true` needs an Ankra platform that knows the setting: on an older one " +
					"an empty list opens the bastion, so the apply fails there before it writes anything.",
				Optional: true,
				Computed: true,
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Delete: true}),
		},
	}
}

func (allowedIPsResource *clusterBastionAllowedIPsResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := allowedIPsResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, config clusterBastionAllowedIPsModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := plan.ClusterID.ValueString()
	lane, ok := resolveBastionAllowlistLane(ctx, apiClient, clusterID, &response.Diagnostics)
	if !ok {
		return
	}
	cidrs := clusterBastionAllowedIPsFromSet(ctx, plan.CIDRs, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	// Read first: a platform that cannot read the list back could not
	// detect drift either, so refuse before writing anything.
	stored, err := apiClient.GetBastionAllowedIPs(ctx, lane, clusterID)
	if err != nil {
		response.Diagnostics.AddError("Unable to read the bastion SSH allowlist", clusterBastionAllowedIPsErrorText(err, clusterID))
		return
	}
	if !clusterBastionSSHRestrictedOffered(config.SSHRestricted, stored, clusterID, &response.Diagnostics) {
		return
	}
	written, err := apiClient.SetBastionAllowedIPs(ctx, lane, clusterID, cidrs, boolPointer(config.SSHRestricted))
	if err != nil {
		response.Diagnostics.AddError("Unable to set the bastion SSH allowlist", clusterBastionAllowedIPsErrorText(err, clusterID))
		return
	}
	plan.ID = plan.ClusterID
	plan.ClusterKind = types.StringValue(lane)
	plan.SSHRestricted = clusterBastionSSHRestrictedWritten(config.SSHRestricted, written, cidrs, clusterID, &response.Diagnostics)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (allowedIPsResource *clusterBastionAllowedIPsResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := allowedIPsResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterBastionAllowedIPsModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := state.ClusterID.ValueString()
	lane := state.ClusterKind.ValueString()
	if lane == "" {
		cluster, err := apiClient.GetClusterByID(ctx, clusterID)
		if err != nil {
			response.Diagnostics.AddError("Unable to read cluster", err.Error())
			return
		}
		if cluster == nil {
			removeMissingCluster(ctx, apiClient, response)
			return
		}
		if !slices.Contains(client.BastionAllowlistLanes, cluster.Kind) {
			response.Diagnostics.AddError("Cluster has no bastion SSH allowlist", clusterBastionAllowlistLaneDetail(clusterID, cluster.Kind))
			return
		}
		lane = cluster.Kind
	}

	allowedIPs, err := apiClient.GetBastionAllowedIPs(ctx, lane, clusterID)
	if removeWhenNotFound(ctx, err, apiClient, response) {
		return
	}
	if err != nil {
		response.Diagnostics.AddError("Unable to read the bastion SSH allowlist", clusterBastionAllowedIPsErrorText(err, clusterID))
		return
	}
	sshRestricted := clusterBastionSSHRestricted(allowedIPs.BastionSSHRestricted, allowedIPs.BastionAllowedIPs)
	if !allowedIPs.Configured && !sshRestricted.ValueBool() {
		// Never set on this bastion (for example a bastion rebuilt since):
		// the list this resource stored is gone, so plan to set it again. A
		// bastion restricted with no list ever stored (one created that way)
		// does hold a posture, and is read as an empty list.
		removeWhenTargetChanged(ctx, apiClient, response)
		return
	}
	state.ID = state.ClusterID
	state.ClusterKind = types.StringValue(lane)
	state.CIDRs = clusterBastionAllowedIPsSet(allowedIPs.BastionAllowedIPs)
	state.SSHRestricted = sshRestricted
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (allowedIPsResource *clusterBastionAllowedIPsResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := allowedIPsResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state, config clusterBastionAllowedIPsModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	cidrs := clusterBastionAllowedIPsFromSet(ctx, plan.CIDRs, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	lane, clusterID := state.ClusterKind.ValueString(), state.ClusterID.ValueString()
	if config.SSHRestricted.ValueBool() {
		stored, err := apiClient.GetBastionAllowedIPs(ctx, lane, clusterID)
		if err != nil {
			response.Diagnostics.AddError("Unable to read the bastion SSH allowlist", clusterBastionAllowedIPsErrorText(err, clusterID))
			return
		}
		if !clusterBastionSSHRestrictedOffered(config.SSHRestricted, stored, clusterID, &response.Diagnostics) {
			return
		}
	}
	written, err := apiClient.SetBastionAllowedIPs(ctx, lane, clusterID, cidrs, boolPointer(config.SSHRestricted))
	if err != nil {
		response.Diagnostics.AddError("Unable to set the bastion SSH allowlist", clusterBastionAllowedIPsErrorText(err, clusterID))
		return
	}
	plan.ID = state.ID
	plan.ClusterKind = state.ClusterKind
	plan.SSHRestricted = clusterBastionSSHRestrictedWritten(config.SSHRestricted, written, cidrs, clusterID, &response.Diagnostics)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete clears the list and sends no restriction, which opens the bastion to
// every source again, also one that was restricted without a list, and
// waits for the operation applying that to settle: a destroy of the whole
// configuration deletes the cluster right after, which would otherwise race
// the bastion update still in flight.
func (allowedIPsResource *clusterBastionAllowedIPsResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := allowedIPsResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state clusterBastionAllowedIPsModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	wait := resolveTimeout(ctx, state.Timeouts.Delete, defaultBastionAllowedIPsClearTimeout, &response.Diagnostics)
	if response.Diagnostics.HasError() {
		return
	}
	clusterID := state.ClusterID.ValueString()
	written, err := apiClient.SetBastionAllowedIPs(ctx, state.ClusterKind.ValueString(), clusterID, []string{}, nil)
	if err != nil {
		if deletedWhenNotFound(ctx, err, apiClient, request.Private, &response.Diagnostics) || response.Diagnostics.HasError() {
			return
		}
		response.Diagnostics.AddError("Unable to clear the bastion SSH allowlist", clusterBastionAllowedIPsErrorText(err, clusterID))
		return
	}
	if written.OperationID == nil || *written.OperationID == "" {
		return
	}
	waitContext, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	if err := awaitBastionAllowedIPsOperation(waitContext, apiClient, *written.OperationID); err != nil {
		response.Diagnostics.AddError("Clearing the bastion SSH allowlist did not finish",
			fmt.Sprintf("The list of cluster %s was cleared, but the operation applying that to the bastion %s. "+
				"Run the destroy again once it has settled; the list is already clear, so it then returns at once.", clusterID, err))
	}
}

// awaitBastionAllowedIPsOperation polls the operation that applies an
// allowlist write until it ends. An operation the platform no longer finds
// (404) has settled; one the token may not read (401, 403) cannot be
// followed, and is not waited for.
func awaitBastionAllowedIPsOperation(ctx context.Context, apiClient *client.Client, operationID string) error {
	for {
		execution, err := apiClient.GetExecution(ctx, operationID)
		switch {
		case client.IsNotFound(err), apiStatus(err) == http.StatusUnauthorized, apiStatus(err) == http.StatusForbidden:
			return nil
		case err == nil && execution.Status == client.ExecutionStatusSuccess:
			return nil
		case err == nil && client.IsExecutionFailed(execution.Status):
			detail := ""
			if execution.ErrorExcerpt != nil && *execution.ErrorExcerpt != "" {
				detail = ": " + *execution.ErrorExcerpt
			}
			return fmt.Errorf("(operation %s) ended %s%s", operationID, execution.Status, detail)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("(operation %s) was still running at the delete timeout", operationID)
		case <-time.After(bastionAllowedIPsPollInterval):
		}
	}
}

// ValidateConfig refuses at plan time the one pair the platform refuses: a
// list with entries beside ssh_restricted = false.
func (allowedIPsResource *clusterBastionAllowedIPsResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var cidrs types.Set
	var sshRestricted types.Bool
	response.Diagnostics.Append(request.Config.GetAttribute(ctx, path.Root("cidrs"), &cidrs)...)
	response.Diagnostics.Append(request.Config.GetAttribute(ctx, path.Root("ssh_restricted"), &sshRestricted)...)
	if response.Diagnostics.HasError() || cidrs.IsUnknown() || sshRestricted.IsNull() || sshRestricted.IsUnknown() {
		return
	}
	if !sshRestricted.ValueBool() && len(cidrs.Elements()) > 0 {
		response.Diagnostics.AddAttributeError(path.Root("ssh_restricted"), "Bastion with an allowlist is restricted",
			"`ssh_restricted` is false but `cidrs` lists sources. A bastion with a list accepts SSH from those sources only, "+
				"so the platform refuses the two together. Remove `ssh_restricted` (or set it to true) to keep the list, or set "+
				"`cidrs` to an empty set to open the bastion to every source.")
	}
}

// ModifyPlan plans ssh_restricted when the configuration leaves it unset: it
// then follows the list, as on the platform, where entries restrict and an
// empty list is open. That makes a bastion restricted or opened outside
// Terraform a planned change. State written before the attribute existed
// holds no value; while nothing else changes it is left alone, so upgrading
// the provider plans no change, and the next read records it.
func (allowedIPsResource *clusterBastionAllowedIPsResource) ModifyPlan(ctx context.Context, request resource.ModifyPlanRequest, response *resource.ModifyPlanResponse) {
	if request.Plan.Raw.IsNull() {
		return
	}
	var configured types.Bool
	var cidrs types.Set
	response.Diagnostics.Append(request.Config.GetAttribute(ctx, path.Root("ssh_restricted"), &configured)...)
	response.Diagnostics.Append(request.Plan.GetAttribute(ctx, path.Root("cidrs"), &cidrs)...)
	if response.Diagnostics.HasError() || !configured.IsNull() {
		return
	}
	if !request.State.Raw.IsNull() && request.Plan.Raw.Equal(request.State.Raw) {
		var recorded types.Bool
		response.Diagnostics.Append(request.State.GetAttribute(ctx, path.Root("ssh_restricted"), &recorded)...)
		if response.Diagnostics.HasError() || recorded.IsNull() {
			return
		}
	}
	planned := types.BoolUnknown()
	if !cidrs.IsUnknown() {
		planned = types.BoolValue(len(cidrs.Elements()) > 0)
	}
	response.Diagnostics.Append(response.Plan.SetAttribute(ctx, path.Root("ssh_restricted"), planned)...)
}

// ImportState imports by cluster id; the read resolves the cluster's kind.
func (allowedIPsResource *clusterBastionAllowedIPsResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	clusterSettingsImportClusterID(ctx, request, response)
}

// resolveBastionAllowlistLane reads the cluster's kind, which names the API
// lane, and refuses a cluster whose bastion has no allowlist.
func resolveBastionAllowlistLane(ctx context.Context, apiClient *client.Client, clusterID string, diagnostics *diag.Diagnostics) (string, bool) {
	cluster, err := apiClient.GetClusterByID(ctx, clusterID)
	if err != nil {
		diagnostics.AddError("Unable to read cluster", err.Error())
		return "", false
	}
	if cluster == nil {
		diagnostics.AddAttributeError(path.Root("cluster_id"), "Cluster not found",
			fmt.Sprintf("No cluster %s is visible to this token.", clusterID))
		return "", false
	}
	if !slices.Contains(client.BastionAllowlistLanes, cluster.Kind) {
		diagnostics.AddAttributeError(path.Root("cluster_id"), "Cluster has no bastion SSH allowlist", clusterBastionAllowlistLaneDetail(clusterID, cluster.Kind))
		return "", false
	}
	return cluster.Kind, true
}

func clusterBastionAllowlistLaneDetail(clusterID, kind string) string {
	return fmt.Sprintf("Cluster %s is of kind %q. The bastion SSH allowlist exists on %s clusters; AWS and Ankra Cloud clusters "+
		"take `bastion_allowed_ips` on the cluster resource.", clusterID, kind, strings.Join(client.BastionAllowlistLanes, ", "))
}

// clusterBastionAllowedIPsErrorText explains the errors the allowlist routes
// answer: a platform without the read answers 405 on it.
func clusterBastionAllowedIPsErrorText(err error, clusterID string) string {
	var apiError *client.APIError
	if errors.As(err, &apiError) && apiError.StatusCode == http.StatusMethodNotAllowed {
		return err.Error() + "\n\nReading the bastion SSH allowlist needs an Ankra platform from 2026-10-18 or later."
	}
	return clusterSettingsErrorText(err, clusterID)
}

// clusterBastionSSHRestricted is the posture the platform holds: the one it
// reports, or, on a platform that does not report one, what the list alone
// means there (entries restrict, an empty list is open).
func clusterBastionSSHRestricted(reported *bool, cidrs []string) types.Bool {
	if reported != nil {
		return types.BoolValue(*reported)
	}
	return types.BoolValue(len(cidrs) > 0)
}

// clusterBastionSSHRestrictedOffered refuses, before anything is written,
// ssh_restricted = true on a platform whose read does not report the
// posture: such a platform ignores the member, and an empty list opens the
// bastion there.
func clusterBastionSSHRestrictedOffered(configured types.Bool, stored *client.BastionAllowedIPs, clusterID string, diagnostics *diag.Diagnostics) bool {
	if !configured.ValueBool() || stored.BastionSSHRestricted != nil {
		return true
	}
	diagnostics.AddAttributeError(path.Root("ssh_restricted"), "Platform cannot restrict a bastion without a list",
		fmt.Sprintf("`ssh_restricted = true` was not applied to cluster %s: this Ankra platform does not report whether a bastion is "+
			"restricted, so it predates the setting and would ignore it. An empty `cidrs` opens the bastion to every source there. "+
			"Nothing was written. Upgrade the platform, or remove `ssh_restricted` and list the sources in `cidrs`.", clusterID))
	return false
}

// clusterBastionSSHRestrictedWritten is the posture after a write, for state.
// A write that asked for ssh_restricted = true and was not answered with it
// is an error: the platform stored the list without the restriction.
func clusterBastionSSHRestrictedWritten(configured types.Bool, written *client.BastionAllowedIPsWrite, cidrs []string, clusterID string, diagnostics *diag.Diagnostics) types.Bool {
	sshRestricted := clusterBastionSSHRestricted(written.BastionSSHRestricted, cidrs)
	if configured.ValueBool() && (written.BastionSSHRestricted == nil || !*written.BastionSSHRestricted) {
		posture := "accepts SSH from every source"
		if sshRestricted.ValueBool() {
			posture = "is restricted to the listed sources only"
		}
		diagnostics.AddAttributeError(path.Root("ssh_restricted"), "Platform did not restrict the bastion",
			fmt.Sprintf("The platform stored the list of cluster %s but did not answer `ssh_restricted = true`, so the bastion now %s. "+
				"Upgrade the platform, or remove `ssh_restricted` and list the sources in `cidrs`.", clusterID, posture))
	}
	return sshRestricted
}

func clusterBastionAllowedIPsFromSet(ctx context.Context, cidrs types.Set, diagnostics *diag.Diagnostics) []string {
	values := []string{}
	if cidrs.IsNull() || cidrs.IsUnknown() {
		return values
	}
	diagnostics.Append(cidrs.ElementsAs(ctx, &values, false)...)
	slices.Sort(values)
	return values
}

func clusterBastionAllowedIPsSet(cidrs []string) types.Set {
	elements := make([]attr.Value, 0, len(cidrs))
	for _, cidr := range cidrs {
		elements = append(elements, types.StringValue(cidr))
	}
	return types.SetValueMust(types.StringType, elements)
}

// clusterBastionAllowedIPsCanonical answers the canonical form the platform
// stores an entry in, or a refusal naming why the platform refuses it.
func clusterBastionAllowedIPsCanonical(entry string) (string, string) {
	if strings.Contains(entry, ":") {
		return "", "is IPv6; the bastion is reached over IPv4, so list IPv4 addresses or CIDRs only"
	}
	candidate := strings.TrimSpace(entry)
	if !strings.Contains(candidate, "/") {
		address := net.ParseIP(candidate)
		if address == nil || address.To4() == nil {
			return "", "is not an IPv4 address or CIDR"
		}
		candidate += "/32"
	}
	address, network, err := net.ParseCIDR(candidate)
	if err != nil || address.To4() == nil {
		return "", "is not an IPv4 address or CIDR"
	}
	if prefixLength, _ := network.Mask.Size(); prefixLength == 0 {
		return "", "allows every source; use an empty set (or destroy the resource) to leave the bastion open"
	}
	return network.String(), ""
}

// clusterBastionAllowedIPsValidator refuses at plan time an entry the
// platform refuses, and one it would store in another spelling, which would
// otherwise plan a change on every run.
type clusterBastionAllowedIPsValidator struct{}

func (clusterBastionAllowedIPsValidator) Description(_ context.Context) string {
	return fmt.Sprintf("at most %d IPv4 CIDRs in canonical form, without 0.0.0.0/0", clusterBastionAllowedIPsMaximum)
}

func (allowedIPsValidator clusterBastionAllowedIPsValidator) MarkdownDescription(ctx context.Context) string {
	return allowedIPsValidator.Description(ctx)
}

func (clusterBastionAllowedIPsValidator) ValidateSet(_ context.Context, request validator.SetRequest, response *validator.SetResponse) {
	if request.ConfigValue.IsNull() || request.ConfigValue.IsUnknown() {
		return
	}
	elements := request.ConfigValue.Elements()
	if len(elements) > clusterBastionAllowedIPsMaximum {
		response.Diagnostics.AddAttributeError(request.Path, "Too many CIDRs",
			fmt.Sprintf("The bastion SSH allowlist holds at most %d entries; this configuration sets %d.", clusterBastionAllowedIPsMaximum, len(elements)))
	}
	for _, element := range elements {
		value, isString := element.(types.String)
		if !isString || value.IsNull() || value.IsUnknown() {
			continue
		}
		entry := value.ValueString()
		canonical, refusal := clusterBastionAllowedIPsCanonical(entry)
		switch {
		case refusal != "":
			response.Diagnostics.AddAttributeError(request.Path, "Invalid CIDR", fmt.Sprintf("Entry %q %s.", entry, refusal))
		case canonical != entry:
			response.Diagnostics.AddAttributeError(request.Path, "CIDR not in canonical form",
				fmt.Sprintf("Entry %q is stored by the platform as %q; write it that way so the plan stays empty.", entry, canonical))
		}
	}
}
