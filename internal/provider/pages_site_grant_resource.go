// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ resource.Resource                   = (*pagesSiteGrantResource)(nil)
	_ resource.ResourceWithConfigure      = (*pagesSiteGrantResource)(nil)
	_ resource.ResourceWithImportState    = (*pagesSiteGrantResource)(nil)
	_ resource.ResourceWithValidateConfig = (*pagesSiteGrantResource)(nil)
)

type pagesSiteGrantResource struct {
	configuredClient
}

type pagesSiteGrantModel struct {
	ID           types.String `tfsdk:"id"`
	SiteName     types.String `tfsdk:"site_name"`
	UserID       types.String `tfsdk:"user_id"`
	Role         types.String `tfsdk:"role"`
	ProjectID    types.String `tfsdk:"project_id"`
	Group        types.String `tfsdk:"group"`
	Email        types.String `tfsdk:"email"`
	Domain       types.String `tfsdk:"domain"`
	AllowOutside types.Bool   `tfsdk:"allow_outside_organisation"`
	EndsAt       types.String `tfsdk:"ends_at"`
	SendEmail    types.Bool   `tfsdk:"send_email"`
	Kind         types.String `tfsdk:"kind"`
	HasEnded     types.Bool   `tfsdk:"has_ended"`
}

// pagesGrantField is one way to name a subject: the kind it asks for, the
// attribute it is configured with and the field of a grant that answers it.
type pagesGrantField struct {
	kind      string
	attribute string
	model     *types.String
	subject   *string
}

func pagesGrantFields(model *pagesSiteGrantModel, subject *client.PagesGrantSubject) []pagesGrantField {
	return []pagesGrantField{
		{kind: "member", attribute: "user_id", model: &model.UserID, subject: &subject.UserID},
		{kind: "role", attribute: "role", model: &model.Role, subject: &subject.Role},
		{kind: "project", attribute: "project_id", model: &model.ProjectID, subject: &subject.ProjectID},
		{kind: "group", attribute: "group", model: &model.Group, subject: &subject.Group},
		{kind: "guest", attribute: "email", model: &model.Email, subject: &subject.Email},
		{kind: "domain", attribute: "domain", model: &model.Domain, subject: &subject.Domain},
	}
}

// NewPagesSiteGrantResource returns the ankra_pages_site_grant resource, the
// counterpart of `ankra pages share` and `unshare`.
func NewPagesSiteGrantResource() resource.Resource {
	return &pagesSiteGrantResource{}
}

func (grantResource *pagesSiteGrantResource) Metadata(_ context.Context, request resource.MetadataRequest, response *resource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_pages_site_grant"
}

func (grantResource *pagesSiteGrantResource) Schema(_ context.Context, _ resource.SchemaRequest, response *resource.SchemaResponse) {
	subject := func(description string, validators ...validator.String) schema.StringAttribute {
		return schema.StringAttribute{
			MarkdownDescription: description + " Changing it replaces the grant.",
			Optional:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			Validators:          append([]validator.String{alertDNSTrimmedValidator{}, costStringLengthValidator{minimum: 1, maximum: 255}}, validators...),
		}
	}
	response.Schema = schema.Schema{
		MarkdownDescription: "Shares one Ankra Pages site with one subject: a member, everyone with a role, everyone who reaches a project, a single sign-on " +
			"group, or somebody outside the organisation. Set exactly one of `user_id`, `role`, `project_id`, `group`, `email` and `domain`.\n\n" +
			"A grant only adds people. Who else opens the site is its access setting (`ankra pages access`): a site set to `named` opens only to " +
			"the people it is shared with.\n\n" +
			"**`email` and `domain` open the site to people outside the organisation.** They are refused at plan unless " +
			"`allow_outside_organisation = true` is set beside them, and they always need `ends_at`. The organisation's rules " +
			"(`ankra_pages_rules`) can refuse them or shorten how long they last.\n\n" +
			"Destroying the resource removes the grant, and ends the guest sessions no other grant covers. When a grant's end passes, the platform may " +
			"put it away; the next plan then shows it as new, and it needs a later `ends_at`.\n\n" +
			"It needs `applications.deploy`, and site sharing switched on for the organisation.",
		Attributes: map[string]schema.Attribute{
			"id":         clusterSettingsIDAttribute("Identifier of the grant."),
			"site_name":  pagesSiteNameAttribute(),
			"user_id":    subject("A member of the organisation: their user id, or their id in the member list."),
			"role":       subject("Everyone with an organisation role: `owner`, `admin`, `operator`, `member`, `viewer`, or the id of a custom role."),
			"project_id": subject("Everyone who reaches a project."),
			"group":      subject("A group, as the organisation's single sign-on sends it. Who is in it is as of each person's last sign-in."),
			"email": subject("**Outside the organisation.** One person, who signs in with a one-time code sent to this address. An address that belongs "+
				"to a member is shared with as that member.", alertDNSLowerCaseValidator{}),
			"domain": subject("**Outside the organisation.** Everyone with an address at this email domain, such as `partner.example`.", alertDNSLowerCaseValidator{}),
			"allow_outside_organisation": schema.BoolAttribute{
				MarkdownDescription: "Set to `true` to confirm that `email` or `domain` opens the site to people outside the organisation. There is no default.",
				Optional:            true,
			},
			"ends_at": schema.StringAttribute{
				MarkdownDescription: "When the grant stops opening the site, as an RFC 3339 time. Unset never ends. Required with `email` and `domain`, at most " +
					"as far ahead as the organisation's `guest_longest_days`. It changes in place.",
				Optional:   true,
				Validators: []validator.String{clusterSettingsRFC3339Validator{}},
			},
			"send_email": schema.BoolAttribute{
				MarkdownDescription: "Whether Ankra emails a member or a guest a link to the site when the grant is created. Defaults to `false`. Changing it " +
					"later sends nothing.",
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
			},
			"kind": schema.StringAttribute{
				MarkdownDescription: "`member`, `role`, `project`, `group`, `guest` or `domain`. An `email` that belongs to a member gives `member`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"has_ended": schema.BoolAttribute{MarkdownDescription: "Whether `ends_at` has passed, so the grant opens nothing.", Computed: true},
		},
	}
}

func (grantResource *pagesSiteGrantResource) ValidateConfig(ctx context.Context, request resource.ValidateConfigRequest, response *resource.ValidateConfigResponse) {
	var config pagesSiteGrantModel
	response.Diagnostics.Append(request.Config.Get(ctx, &config)...)
	if response.Diagnostics.HasError() {
		return
	}
	named, isAnyUnknown := []string{}, false
	for _, field := range pagesGrantFields(&config, &client.PagesGrantSubject{}) {
		isAnyUnknown = isAnyUnknown || field.model.IsUnknown()
		if !field.model.IsNull() && !field.model.IsUnknown() {
			named = append(named, field.attribute)
		}
	}
	if len(named) > 1 || (len(named) == 0 && !isAnyUnknown) {
		response.Diagnostics.AddError("Invalid grant subject", "Set exactly one of user_id, role, project_id, group, email and domain.")
		return
	}
	if config.Email.IsNull() && config.Domain.IsNull() {
		return
	}
	if !config.AllowOutside.IsUnknown() && !config.AllowOutside.ValueBool() {
		response.Diagnostics.AddAttributeError(path.Root("allow_outside_organisation"), "Sharing outside the organisation",
			"This grant opens the site to people outside the organisation. Set allow_outside_organisation = true to confirm it.")
	}
	if config.EndsAt.IsNull() {
		response.Diagnostics.AddAttributeError(path.Root("ends_at"), "Access from outside always ends", "Set ends_at for an email or a domain.")
	}
}

func (grantResource *pagesSiteGrantResource) Create(ctx context.Context, request resource.CreateRequest, response *resource.CreateResponse) {
	apiClient := grantResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan pagesSiteGrantModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	if response.Diagnostics.HasError() {
		return
	}
	var subject client.PagesGrantSubject
	for _, field := range pagesGrantFields(&plan, &subject) {
		if !field.model.IsNull() {
			subject.Kind = field.kind
			*field.subject = field.model.ValueString()
		}
	}
	isOutside := subject.Kind == "guest" || subject.Kind == "domain"
	if isOutside && !plan.AllowOutside.ValueBool() {
		response.Diagnostics.AddError("Sharing outside the organisation", "Set allow_outside_organisation = true to confirm it. Nothing was shared.")
		return
	}
	siteName := plan.SiteName.ValueString()
	grant, addError := apiClient.AddPagesGrant(ctx, siteName, subject, stringPointer(plan.EndsAt), plan.SendEmail.ValueBool())
	if addError != nil {
		detail := pagesErrorText(addError)
		if pagesHasCode(addError, client.PagesCodeGrantExists) {
			detail += " To manage that grant here, import it: terraform import <address> " + siteName + "/<grant_id> (`ankra pages sharing " + siteName + " -o json` lists the ids)."
		}
		response.Diagnostics.AddError("Unable to share the site", detail)
		return
	}
	plan.ID, plan.Kind, plan.HasEnded = types.StringValue(grant.ID), types.StringValue(grant.Kind), types.BoolValue(grant.HasEnded)
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

func (grantResource *pagesSiteGrantResource) Read(ctx context.Context, request resource.ReadRequest, response *resource.ReadResponse) {
	apiClient := grantResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pagesSiteGrantModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	grants, readError := apiClient.ListPagesGrants(ctx, state.SiteName.ValueString())
	if readError != nil {
		if !pagesReadGone(ctx, readError, apiClient, response) {
			response.Diagnostics.AddError("Unable to read who the site is shared with", pagesErrorText(readError))
		}
		return
	}
	index := slices.IndexFunc(grants, func(grant client.PagesGrant) bool { return grant.ID == state.ID.ValueString() })
	if index < 0 {
		response.State.RemoveResource(ctx)
		return
	}
	pagesGrantApply(&state, grants[index])
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
	response.Diagnostics.Append(trackScope(ctx, apiClient, response.Private)...)
}

// Update changes when the grant ends. The other arguments that do not replace
// it only say how it is created.
func (grantResource *pagesSiteGrantResource) Update(ctx context.Context, request resource.UpdateRequest, response *resource.UpdateResponse) {
	apiClient := grantResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var plan, state pagesSiteGrantModel
	response.Diagnostics.Append(request.Plan.Get(ctx, &plan)...)
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	plan.HasEnded = state.HasEnded
	if !plan.EndsAt.Equal(state.EndsAt) {
		if changeError := apiClient.SetPagesGrantEnd(ctx, plan.SiteName.ValueString(), plan.ID.ValueString(), stringPointer(plan.EndsAt)); changeError != nil {
			response.Diagnostics.AddError("Unable to change when the grant ends", pagesErrorText(changeError))
			return
		}
		plan.HasEnded = types.BoolValue(clusterSettingsIsPast(plan.EndsAt.ValueString()))
	}
	response.Diagnostics.Append(response.State.Set(ctx, &plan)...)
}

// Delete stops sharing the site with the subject.
func (grantResource *pagesSiteGrantResource) Delete(ctx context.Context, request resource.DeleteRequest, response *resource.DeleteResponse) {
	apiClient := grantResource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state pagesSiteGrantModel
	response.Diagnostics.Append(request.State.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	pagesDeleteFailed(ctx, "Unable to stop sharing the site", apiClient.RemovePagesGrant(ctx, state.SiteName.ValueString(), state.ID.ValueString()),
		apiClient, request.Private, &response.Diagnostics)
}

// ImportState imports by "<site_name>/<grant_id>".
func (grantResource *pagesSiteGrantResource) ImportState(ctx context.Context, request resource.ImportStateRequest, response *resource.ImportStateResponse) {
	parts, splitError := applicationSplitImportID(request.ID, "site_name", "grant_id")
	if splitError != nil {
		response.Diagnostics.AddError("Invalid import ID", splitError.Error())
		return
	}
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("site_name"), parts[0])...)
	response.Diagnostics.Append(response.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

// pagesGrantApply reads the grant into the model. A grant keeps its subject
// for life, so a subject in state stays as it is written there; one that is
// not known yet, right after an import, comes from the platform.
func pagesGrantApply(model *pagesSiteGrantModel, grant client.PagesGrant) {
	fields := pagesGrantFields(model, &grant.PagesGrantSubject)
	isNamed := slices.ContainsFunc(fields, func(field pagesGrantField) bool { return !field.model.IsNull() })
	if !isNamed {
		for _, field := range fields {
			if strings.EqualFold(field.kind, grant.Kind) {
				*field.model = optionalString(*field.subject)
			}
		}
		if grant.Kind == "guest" || grant.Kind == "domain" {
			model.AllowOutside = types.BoolValue(true)
		}
	}
	if model.SendEmail.IsNull() {
		model.SendEmail = types.BoolValue(false)
	}
	model.Kind = types.StringValue(grant.Kind)
	model.EndsAt = clusterSettingsTimestamp(model.EndsAt, grant.EndsAt)
	model.HasEnded = types.BoolValue(grant.HasEnded)
}
