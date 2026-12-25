package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mecanoc/terraform-provider-fleetspace/internal/client"
)

type spaceDataSource struct{ data *providerData }

func newSpaceDataSource() datasource.DataSource { return &spaceDataSource{} }

type gaugeModel struct {
	Used  types.Int64 `tfsdk:"used"`
	Limit types.Int64 `tfsdk:"limit"`
}

type usageModel struct {
	VMs       gaugeModel `tfsdk:"vms"`
	VCPUs     gaugeModel `tfsdk:"vcpus"`
	MemoryMiB gaugeModel `tfsdk:"memory_mib"`
	DiskGiB   gaugeModel `tfsdk:"disk_gib"`
	Images    gaugeModel `tfsdk:"images"`
	ImagesGiB gaugeModel `tfsdk:"images_gib"`
}

type networkModel struct {
	ID      types.String `tfsdk:"id"`
	Name    types.String `tfsdk:"name"`
	Subnet  types.String `tfsdk:"subnet"`
	Default types.Bool   `tfsdk:"default"`
}

type storageModel struct {
	ID      types.String `tfsdk:"id"`
	Default types.Bool   `tfsdk:"default"`
}

type backupPlanModel struct {
	ID    types.String `tfsdk:"id"`
	Label types.String `tfsdk:"label"`
}

type spaceModel struct {
	ID             types.String      `tfsdk:"id"`
	Name           types.String      `tfsdk:"name"`
	Suspended      types.Bool        `tfsdk:"suspended"`
	NamePrefix     types.String      `tfsdk:"name_prefix"`
	Networks       []networkModel    `tfsdk:"networks"`
	Storages       []storageModel    `tfsdk:"storages"`
	BackupPlans    []backupPlanModel `tfsdk:"backup_plans"`
	CPUTypes       []types.String    `tfsdk:"cpu_types"`
	MaxUploadBytes types.Int64       `tfsdk:"max_upload_bytes"`
	Usage          *usageModel       `tfsdk:"usage"`
}

func (d *spaceDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_space"
}

func (d *spaceDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = fromProviderData(req.ProviderData, &resp.Diagnostics)
}

func (d *spaceDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := schema.StringAttribute{Computed: true}
	boolean := schema.BoolAttribute{Computed: true}
	gauge := schema.SingleNestedAttribute{Computed: true, Attributes: map[string]schema.Attribute{
		"used":  schema.Int64Attribute{Computed: true},
		"limit": schema.Int64Attribute{Computed: true},
	}}
	list := func(attrs map[string]schema.Attribute) schema.Attribute {
		return schema.ListNestedAttribute{Computed: true, NestedObject: schema.NestedAttributeObject{Attributes: attrs}}
	}
	resp.Schema = schema.Schema{
		Description: "What the space offers, and what is left of its quotas.",
		Attributes: map[string]schema.Attribute{
			"id": str, "name": str, "suspended": boolean,
			"name_prefix":      schema.StringAttribute{Computed: true, Description: "Every VM name and every tag starts with it."},
			"networks":         list(map[string]schema.Attribute{"id": str, "name": str, "subnet": str, "default": boolean}),
			"storages":         list(map[string]schema.Attribute{"id": str, "default": boolean}),
			"backup_plans":     list(map[string]schema.Attribute{"id": str, "label": str}),
			"cpu_types":        schema.ListAttribute{Computed: true, ElementType: types.StringType},
			"max_upload_bytes": schema.Int64Attribute{Computed: true},
			"usage": schema.SingleNestedAttribute{Computed: true, Attributes: map[string]schema.Attribute{
				"vms": gauge, "vcpus": gauge, "memory_mib": gauge, "disk_gib": gauge, "images": gauge, "images_gib": gauge,
			}},
		},
	}
}

func (d *spaceDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	s, err := d.data.client.GetSpace(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the space", err.Error())
		return
	}
	g := func(x client.Gauge) gaugeModel {
		return gaugeModel{Used: types.Int64Value(x.Used), Limit: types.Int64Value(x.Limit)}
	}
	m := spaceModel{
		ID: types.StringValue(s.ID), Name: types.StringValue(s.Name), Suspended: types.BoolValue(s.Suspended),
		NamePrefix: types.StringValue(s.NamePrefix), MaxUploadBytes: types.Int64Value(s.MaxUploadBytes),
		Networks: []networkModel{}, Storages: []storageModel{}, BackupPlans: []backupPlanModel{}, CPUTypes: []types.String{},
		Usage: &usageModel{VMs: g(s.Usage.VMs), VCPUs: g(s.Usage.VCPUs), MemoryMiB: g(s.Usage.MemoryMiB),
			DiskGiB: g(s.Usage.DiskGiB), Images: g(s.Usage.Images), ImagesGiB: g(s.Usage.ImagesGiB)},
	}
	for _, n := range s.Networks {
		m.Networks = append(m.Networks, networkModel{types.StringValue(n.ID), types.StringValue(n.Name), types.StringPointerValue(n.Subnet), types.BoolValue(n.Default)})
	}
	for _, st := range s.Storages {
		m.Storages = append(m.Storages, storageModel{types.StringValue(st.ID), types.BoolValue(st.Default)})
	}
	for _, b := range s.BackupPlans {
		m.BackupPlans = append(m.BackupPlans, backupPlanModel{types.StringValue(b.ID), types.StringValue(b.Label)})
	}
	for _, c := range s.CPUTypes {
		m.CPUTypes = append(m.CPUTypes, types.StringValue(c))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
