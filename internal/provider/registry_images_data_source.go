// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"math"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"ankra.io/terraform-provider-ankra/internal/client"
)

var (
	_ datasource.DataSource              = (*registryImagesDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*registryImagesDataSource)(nil)
)

// registryDefaultProject is the name the platform gives the organisation's
// own registry project.
const registryDefaultProject = "default"

type registryImagesDataSource struct {
	configuredDataSourceClient
}

type registryImageScanModel struct {
	Status         types.String     `tfsdk:"status"`
	HasSummary     types.Bool       `tfsdk:"has_summary"`
	Severity       types.String     `tfsdk:"severity"`
	Total          types.Int64      `tfsdk:"total"`
	Fixable        types.Int64      `tfsdk:"fixable"`
	SeverityCounts map[string]int64 `tfsdk:"severity_counts"`
	CompletedAt    types.String     `tfsdk:"completed_at"`
}

type registryImageItemModel struct {
	Digest    types.String            `tfsdk:"digest"`
	Tags      types.List              `tfsdk:"tags"`
	SizeBytes types.Int64             `tfsdk:"size_bytes"`
	PushedAt  types.String            `tfsdk:"pushed_at"`
	PulledAt  types.String            `tfsdk:"pulled_at"`
	Scan      *registryImageScanModel `tfsdk:"scan"`
}

type registryImagesDataSourceModel struct {
	ID         types.String             `tfsdk:"id"`
	Project    types.String             `tfsdk:"project"`
	Repository types.String             `tfsdk:"repository"`
	MaxImages  types.Int64              `tfsdk:"max_images"`
	Path       types.String             `tfsdk:"path"`
	HasMore    types.Bool               `tfsdk:"has_more"`
	Images     []registryImageItemModel `tfsdk:"images"`
}

// NewRegistryImagesDataSource returns the ankra_registry_images data source,
// the counterpart of `ankra registry images`.
func NewRegistryImagesDataSource() datasource.DataSource {
	return &registryImagesDataSource{}
}

func (imagesDataSource *registryImagesDataSource) Metadata(_ context.Context, request datasource.MetadataRequest, response *datasource.MetadataResponse) {
	response.TypeName = request.ProviderTypeName + "_registry_images"
}

func (imagesDataSource *registryImagesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, response *datasource.SchemaResponse) {
	computedString := func(description string) schema.StringAttribute {
		return schema.StringAttribute{MarkdownDescription: description, Computed: true}
	}
	computedInt64 := func(description string) schema.Int64Attribute {
		return schema.Int64Attribute{MarkdownDescription: description, Computed: true}
	}
	response.Schema = schema.Schema{
		MarkdownDescription: "Lists the images of one repository on the Ankra registry, newest push first, with their tags, size and " +
			"vulnerability scan. Signatures and attestations are left out. A repository the project does not hold, or a project " +
			"the registry cannot show, is an error and never an empty list. The counterpart of `ankra registry images`.",
		Attributes: map[string]schema.Attribute{
			"id": computedString("Identifier of the listing, `<project>/<repository>`."),
			"project": schema.StringAttribute{
				MarkdownDescription: "Registry project that holds the repository: `default`, the organisation's own, or the name of an " +
					"extra project. Defaults to `default`.",
				Optional: true,
				Computed: true,
			},
			"repository": schema.StringAttribute{
				MarkdownDescription: "Repository name inside the project, such as `storefront/api`, without the registry host or a tag.",
				Required:            true,
			},
			"max_images": schema.Int64Attribute{
				MarkdownDescription: "Read at most this many images, the newest ones. Unset, every image is read.",
				Optional:            true,
				Validators:          []validator.Int64{costInt64RangeValidator{minimum: 1, maximum: math.MaxInt32}},
			},
			"path": computedString("Path the images are pulled from on the registry, without the host or a tag."),
			"has_more": schema.BoolAttribute{
				MarkdownDescription: "Whether the list stopped at `max_images` with more of the repository left to read.",
				Computed:            true,
			},
			"images": schema.ListNestedAttribute{
				MarkdownDescription: "Images of the repository, newest push first.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"digest":     computedString("Image digest, `sha256:...`."),
						"tags":       schema.ListAttribute{MarkdownDescription: "Tags on the image; empty for an untagged one.", ElementType: types.StringType, Computed: true},
						"size_bytes": computedInt64("Compressed size in bytes: what a pull downloads."),
						"pushed_at":  computedString("When the image was pushed."),
						"pulled_at":  computedString("When the image was last pulled; null if never."),
						"scan": schema.SingleNestedAttribute{
							MarkdownDescription: "Vulnerability scan of the image; null when the registry holds none, which says nothing about its vulnerabilities.",
							Computed:            true,
							Attributes: map[string]schema.Attribute{
								"status": computedString("`not_started`, `running`, `succeeded` or `failed`."),
								"has_summary": schema.BoolAttribute{
									MarkdownDescription: "Whether the scan reported its counts. A succeeded scan without them is unknown, not clean.",
									Computed:            true,
								},
								"severity": computedString("Highest severity found; null until the scan succeeded."),
								"total":    computedInt64("Vulnerabilities found; null unless `has_summary`."),
								"fixable":  computedInt64("Vulnerabilities with a fixed version; null unless `has_summary`."),
								"severity_counts": schema.MapAttribute{
									MarkdownDescription: "Vulnerabilities by severity; null unless `has_summary`.",
									ElementType:         types.Int64Type,
									Computed:            true,
								},
								"completed_at": computedString("When the scan finished; null until then."),
							},
						},
					},
				},
			},
		},
	}
}

func (imagesDataSource *registryImagesDataSource) Read(ctx context.Context, request datasource.ReadRequest, response *datasource.ReadResponse) {
	apiClient := imagesDataSource.requireClient(&response.Diagnostics)
	if apiClient == nil {
		return
	}
	var state registryImagesDataSourceModel
	response.Diagnostics.Append(request.Config.Get(ctx, &state)...)
	if response.Diagnostics.HasError() {
		return
	}
	project := state.Project.ValueString()
	if project == "" {
		project = registryDefaultProject
	}
	list, err := apiClient.ListRegistryImages(ctx, project, state.Repository.ValueString(), int(state.MaxImages.ValueInt64()))
	if err != nil {
		summary := "Unable to list registry images"
		if client.IsNotFound(err) {
			summary = "Registry repository not found"
		}
		response.Diagnostics.AddError(summary, credentialAPIErrorText(err))
		return
	}
	if state.Project.IsNull() {
		state.Project = types.StringValue(project)
	}
	state.ID = types.StringValue(list.Project + "/" + list.Repository)
	state.Path = types.StringValue(list.Path)
	state.HasMore = types.BoolValue(list.HasMore)
	state.Images = make([]registryImageItemModel, 0, len(list.Images))
	for _, image := range list.Images {
		tags := image.Tags
		if tags == nil {
			tags = []string{}
		}
		state.Images = append(state.Images, registryImageItemModel{
			Digest:    types.StringValue(image.Digest),
			Tags:      listFromStrings(tags),
			SizeBytes: types.Int64Value(image.SizeBytes),
			PushedAt:  optionalString(image.PushedAt),
			PulledAt:  types.StringPointerValue(image.PulledAt),
			Scan:      registryImageScanFromAPI(image.Scan),
		})
	}
	response.Diagnostics.Append(response.State.Set(ctx, &state)...)
}

// registryImageScanFromAPI keeps the counts null unless the scan reported
// them: the platform answers zeros beside has_summary false.
func registryImageScanFromAPI(scan *client.RegistryImageScan) *registryImageScanModel {
	if scan == nil {
		return nil
	}
	model := &registryImageScanModel{
		Status:      types.StringValue(scan.Status),
		HasSummary:  types.BoolValue(scan.HasSummary),
		Severity:    types.StringPointerValue(scan.Severity),
		CompletedAt: types.StringPointerValue(scan.CompletedAt),
	}
	if !scan.HasSummary {
		return model
	}
	model.Total = types.Int64Value(scan.Total)
	model.Fixable = types.Int64Value(scan.Fixable)
	model.SeverityCounts = scan.SeverityCounts
	if model.SeverityCounts == nil {
		model.SeverityCounts = map[string]int64{}
	}
	return model
}
