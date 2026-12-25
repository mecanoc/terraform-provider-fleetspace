package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mecanoc/terraform-provider-fleetspace/internal/client"
)

type imageResource struct{ data *providerData }

var (
	_ resource.ResourceWithModifyPlan  = (*imageResource)(nil)
	_ resource.ResourceWithImportState = (*imageResource)(nil)
)

func newImageResource() resource.Resource { return &imageResource{} }

type imageModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	Format           types.String `tfsdk:"format"`
	Source           types.String `tfsdk:"source"`
	SHA256           types.String `tfsdk:"sha256"`
	SizeBytes        types.Int64  `tfsdk:"size_bytes"`
	VirtualSizeBytes types.Int64  `tfsdk:"virtual_size_bytes"`
}

func (r *imageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_image"
}

func (r *imageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = fromProviderData(req.ProviderData, &resp.Diagnostics)
}

func (r *imageResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keepS := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	keepI := []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A disk image or an installation ISO, sent from a local file.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, PlanModifiers: keepS},
			"name": schema.StringAttribute{Required: true, PlanModifiers: replace,
				Description: "Unique in the space, 80 characters at most.",
				Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._+-]{0,79}$`),
					"letters, digits, spaces and . _ + -, 80 characters at most")}},
			"format": schema.StringAttribute{Required: true, PlanModifiers: replace,
				Description: "qcow2 or raw for a disk, iso for a CD-ROM.",
				Validators:  []validator.String{stringvalidator.OneOf("qcow2", "raw", "iso")}},
			"source": schema.StringAttribute{Required: true,
				Description: "Path of the local file, decompressed. Once the image is sent, the file may be removed."},
			"sha256": schema.StringAttribute{Optional: true, Computed: true,
				Description: "SHA-256 of the file. Computed from the file at each plan when absent. A new value makes a new image.",
				Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[0-9a-f]{64}$`),
					"64 lower-case hexadecimal digits")}},
			"size_bytes": schema.Int64Attribute{Computed: true, PlanModifiers: keepI},
			"virtual_size_bytes": schema.Int64Attribute{Computed: true, PlanModifiers: keepI,
				Description: "Size of the disk it holds: the smallest size_gib of a disk made from it."},
		},
	}
}

func hashFile(name string) (string, int64, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

// ModifyPlan replaces the image when the content of the file changed, whatever its path.
func (r *imageResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan, cfg imageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	var state *imageModel
	if !req.State.Raw.IsNull() {
		state = &imageModel{}
		resp.Diagnostics.Append(req.State.Get(ctx, state)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	sum := cfg.SHA256
	if sum.IsNull() && plan.Source.IsUnknown() {
		sum = types.StringUnknown()
	} else if sum.IsNull() {
		s, _, err := hashFile(plan.Source.ValueString())
		switch {
		case err == nil:
			sum = types.StringValue(s)
		case errors.Is(err, os.ErrNotExist) && state != nil && state.Source.Equal(plan.Source):
			sum = state.SHA256 // already sent: the file is no longer needed
		default:
			resp.Diagnostics.AddAttributeError(path.Root("source"), "Cannot read the image file", err.Error())
			return
		}
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("sha256"), sum)...)
	if state != nil && !sum.Equal(state.SHA256) {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("sha256"))
	}
}

func (r *imageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan imageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	file := plan.Source.ValueString()
	sum, size, err := hashFile(file)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("source"), "Cannot read the image file", err.Error())
		return
	}
	if !plan.SHA256.IsUnknown() && plan.SHA256.ValueString() != sum {
		resp.Diagnostics.AddAttributeError(path.Root("sha256"), "The file does not match its SHA-256",
			"Expected "+plan.SHA256.ValueString()+", the file has "+sum+".")
		return
	}
	img, err := r.data.client.CreateImage(ctx, client.ImageCreate{
		Name: plan.Name.ValueString(), Format: plan.Format.ValueString(), SizeBytes: size, SHA256: sum})
	if err != nil {
		resp.Diagnostics.AddError("Cannot declare the image", err.Error())
		return
	}
	// Recorded before the upload: a failed one leaves a tainted image, replaced at the next apply.
	plan.ID = types.StringValue(img.ID)
	plan.SHA256 = types.StringValue(sum)
	plan.SizeBytes = types.Int64Value(size)
	plan.VirtualSizeBytes = types.Int64Null()
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.data.client.UploadImage(ctx, img.ID, file); err != nil {
		resp.Diagnostics.AddError("Cannot send the image", err.Error())
		return
	}
	img, err = r.data.client.GetImage(ctx, img.ID)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the image", err.Error())
		return
	}
	if img.State != "ready" {
		resp.Diagnostics.AddError("The image is not ready", "Its state is "+img.State+".")
		return
	}
	plan.VirtualSizeBytes = types.Int64PointerValue(img.VirtualSizeBytes)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *imageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m imageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	img, err := r.data.client.GetImage(ctx, m.ID.ValueString())
	if errors.Is(err, client.ErrNotFound) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the image", err.Error())
		return
	}
	if img.State == "failed" {
		reason := "No reason given."
		if img.Error != nil {
			reason = img.Error.Code + ": " + img.Error.Message
		}
		resp.Diagnostics.AddWarning("The image "+img.Name+" is in state failed", reason)
	}
	m.Name = types.StringValue(img.Name)
	m.Format = types.StringValue(img.Format)
	m.SHA256 = types.StringValue(img.SHA256)
	m.SizeBytes = types.Int64Value(img.SizeBytes)
	m.VirtualSizeBytes = types.Int64PointerValue(img.VirtualSizeBytes)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Update only records a new path for the same content: everything else replaces the image.
func (r *imageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan imageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *imageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m imageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.data.client.DeleteImage(ctx, m.ID.ValueString()); err != nil && !errors.Is(err, client.ErrNotFound) {
		resp.Diagnostics.AddError("Cannot delete the image", err.Error())
	}
}

func (r *imageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
