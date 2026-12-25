package provider

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const noBackup = "none"

type cpuModel struct {
	Cores   types.Int64  `tfsdk:"cores"`
	Sockets types.Int64  `tfsdk:"sockets"`
	Type    types.String `tfsdk:"type"`
	NUMA    types.Bool   `tfsdk:"numa"`
}

type diskModel struct {
	ID       types.String `tfsdk:"id"`
	Image    types.String `tfsdk:"image"`
	SizeGiB  types.Int64  `tfsdk:"size_gib"`
	Storage  types.String `tfsdk:"storage"`
	Bus      types.String `tfsdk:"bus"`
	Discard  types.Bool   `tfsdk:"discard"`
	SSD      types.Bool   `tfsdk:"ssd"`
	IOThread types.Bool   `tfsdk:"iothread"`
	Cache    types.String `tfsdk:"cache"`
	Backup   types.Bool   `tfsdk:"backup"`
	IOPS     types.Int64  `tfsdk:"iops"`
	MBps     types.Int64  `tfsdk:"mbps"`
}

type nicModel struct {
	ID        types.String `tfsdk:"id"`
	Network   types.String `tfsdk:"network"`
	Model     types.String `tfsdk:"model"`
	MAC       types.String `tfsdk:"mac"`
	Connected types.Bool   `tfsdk:"connected"`
	RateMBps  types.Int64  `tfsdk:"rate_mbps"`
	Queues    types.Int64  `tfsdk:"queues"`
}

type cloudInitModel struct {
	UserData      types.String `tfsdk:"user_data"`
	NetworkConfig types.String `tfsdk:"network_config"`
	MetaData      types.String `tfsdk:"meta_data"`
	Version       types.Int64  `tfsdk:"version"`
}

type vmModel struct {
	ID              types.String `tfsdk:"id"`
	VMID            types.Int64  `tfsdk:"vmid"`
	Name            types.String `tfsdk:"name"`
	Description     types.String `tfsdk:"description"`
	Tags            types.Set    `tfsdk:"tags"`
	BackupPlan      types.String `tfsdk:"backup_plan"`
	CPU             types.Object `tfsdk:"cpu"`
	MemoryMiB       types.Int64  `tfsdk:"memory_mib"`
	BalloonMiB      types.Int64  `tfsdk:"balloon_mib"`
	BootDisk        types.Object `tfsdk:"boot_disk"`
	DataDisks       types.Map    `tfsdk:"data_disks"`
	NICs            types.Map    `tfsdk:"nics"`
	CDROM           types.String `tfsdk:"cdrom"`
	CloudInit       types.Object `tfsdk:"cloud_init"`
	OSType          types.String `tfsdk:"os_type"`
	Machine         types.String `tfsdk:"machine"`
	Firmware        types.String `tfsdk:"firmware"`
	SecureBoot      types.Bool   `tfsdk:"secure_boot"`
	TPM             types.Bool   `tfsdk:"tpm"`
	SerialConsole   types.Bool   `tfsdk:"serial_console"`
	RNG             types.Bool   `tfsdk:"rng"`
	Watchdog        types.String `tfsdk:"watchdog"`
	BootOrder       types.List   `tfsdk:"boot_order"`
	GuestAgent      types.Bool   `tfsdk:"guest_agent"`
	OnBoot          types.Bool   `tfsdk:"on_boot"`
	Protected       types.Bool   `tfsdk:"protected"`
	Started         types.Bool   `tfsdk:"started"`
	AllowStop       types.Bool   `tfsdk:"allow_stopping_for_update"`
	RestartRequired types.Bool   `tfsdk:"restart_required"`
}

var (
	cpuTypes = map[string]attr.Type{"cores": types.Int64Type, "sockets": types.Int64Type, "type": types.StringType, "numa": types.BoolType}

	diskTypes = map[string]attr.Type{"id": types.StringType, "image": types.StringType, "size_gib": types.Int64Type,
		"storage": types.StringType, "bus": types.StringType, "discard": types.BoolType, "ssd": types.BoolType,
		"iothread": types.BoolType, "cache": types.StringType, "backup": types.BoolType, "iops": types.Int64Type, "mbps": types.Int64Type}

	nicTypes = map[string]attr.Type{"id": types.StringType, "network": types.StringType, "model": types.StringType,
		"mac": types.StringType, "connected": types.BoolType, "rate_mbps": types.Int64Type, "queues": types.Int64Type}

	cloudInitTypes = map[string]attr.Type{"user_data": types.StringType, "network_config": types.StringType,
		"meta_data": types.StringType, "version": types.Int64Type}
)

// UseNonNullStateForUnknown and not UseStateForUnknown: the latter plans null for
// the computed values of a disk or a card just added to a map.
func diskAttributes(boot bool) map[string]schema.Attribute {
	size := "Size in GiB. A disk only grows."
	if boot {
		size += " At least the size of the image, which it takes when absent."
	} else {
		size += " Required without an image."
	}
	return map[string]schema.Attribute{
		"id":       schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()}},
		"image":    schema.StringAttribute{Optional: true, Description: "Id of a qcow2 or raw image to copy. Absent: an empty disk."},
		"size_gib": schema.Int64Attribute{Optional: true, Computed: true, Description: size, Validators: []validator.Int64{int64validator.Between(1, 65536)}, PlanModifiers: []planmodifier.Int64{int64planmodifier.UseNonNullStateForUnknown()}},
		"storage":  schema.StringAttribute{Optional: true, Computed: true, Description: "One of the storages of the space.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()}},
		"bus":      schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("scsi"), Validators: []validator.String{stringvalidator.OneOf("scsi", "virtio", "sata")}},
		"discard":  schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true)},
		"ssd":      schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), Description: "Presented as an SSD. Not with virtio."},
		"iothread": schema.BoolAttribute{Optional: true, Description: "scsi and virtio only, on by default there."},
		"cache":    schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("none"), Validators: []validator.String{stringvalidator.OneOf("none", "writethrough", "writeback", "directsync")}},
		"backup":   schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), Description: "Included in the backups. When false, the VM cannot be restored while this disk exists."},
		"iops":     schema.Int64Attribute{Optional: true, Validators: []validator.Int64{int64validator.Between(10, 1000000)}},
		"mbps":     schema.Int64Attribute{Optional: true, Validators: []validator.Int64{int64validator.Between(1, 100000)}},
	}
}

func vmSchema() schema.Schema {
	flag := func(def bool, desc string) schema.Attribute {
		return schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(def), Description: desc}
	}
	choice := func(def, desc string, values ...string) schema.Attribute {
		return schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(def), Description: desc,
			Validators: []validator.String{stringvalidator.OneOf(values...)}}
	}
	seed := func(required bool, max int, desc string) schema.Attribute {
		return schema.StringAttribute{Required: required, Optional: !required, WriteOnly: true, Sensitive: true, Description: desc,
			Validators: []validator.String{stringvalidator.LengthBetween(1, max)}}
	}
	return schema.Schema{
		Description: "A virtual machine of the space.",
		Attributes: map[string]schema.Attribute{
			"id":   schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()}},
			"vmid": schema.Int64Attribute{Computed: true, Description: "Number of the VM on its cluster.", PlanModifiers: []planmodifier.Int64{int64planmodifier.UseNonNullStateForUnknown()}},
			"name": schema.StringAttribute{Required: true, Description: "Starts with the prefix of the space.",
				Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`), "a host name: lower-case letters, digits and dashes, 63 characters at most")}},
			"description": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""), Validators: []validator.String{stringvalidator.LengthAtMost(4096)}},
			"tags": schema.SetAttribute{Optional: true, Computed: true, ElementType: types.StringType, Description: "Each one starts with the prefix of the space.",
				Default: setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})), Validators: []validator.Set{setvalidator.SizeAtMost(16)}},
			"backup_plan": schema.StringAttribute{Required: true, Description: "One of the backup plans of the space, or \"none\" to say explicitly that the VM is not backed up.",
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
			"cpu": schema.SingleNestedAttribute{Required: true, Attributes: map[string]schema.Attribute{
				"cores":   schema.Int64Attribute{Required: true, Description: "Per socket.", Validators: []validator.Int64{int64validator.Between(1, 128)}},
				"sockets": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(1), Validators: []validator.Int64{int64validator.Between(1, 4)}},
				"type":    schema.StringAttribute{Optional: true, Computed: true, Description: "One of the CPU types of the space; its first one when absent.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()}},
				"numa":    flag(false, "Changing it replaces the VM."),
			}},
			"memory_mib":  schema.Int64Attribute{Required: true, Validators: []validator.Int64{int64validator.Between(128, 4194304)}},
			"balloon_mib": schema.Int64Attribute{Optional: true, Description: "Memory the VM may be brought down to. 0 turns ballooning off.", Validators: []validator.Int64{int64validator.Between(0, 4194304)}},
			"boot_disk": schema.SingleNestedAttribute{Required: true, Attributes: diskAttributes(true),
				Description: "Only size_gib changes in place. Anything else, the image included, replaces the VM."},
			"data_disks": schema.MapNestedAttribute{Optional: true, NestedObject: schema.NestedAttributeObject{Attributes: diskAttributes(false)},
				Description: "Other disks, under names of your own. Removing a name deletes the disk and its data.",
				Validators:  []validator.Map{mapvalidator.SizeAtMost(7)}},
			"nics": schema.MapNestedAttribute{Required: true, Description: "Network cards, under names of your own, created in alphabetical order. {} for none.",
				Validators: []validator.Map{mapvalidator.SizeAtMost(8)},
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":        schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()}},
					"network":   schema.StringAttribute{Optional: true, Computed: true, Description: "One of the networks of the space; the default one when absent.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()}},
					"model":     choice("virtio", "Changing it replaces the card.", "virtio", "e1000", "e1000e", "vmxnet3"),
					"mac":       schema.StringAttribute{Optional: true, Computed: true, Description: "Unicast address; drawn at random when absent.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()}, Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[0-9A-Fa-f][02468ACEace](:[0-9A-Fa-f]{2}){5}$`), "a unicast address such as BC:24:11:00:00:10")}},
					"connected": flag(true, "false: the cable is unplugged."),
					"rate_mbps": schema.Int64Attribute{Optional: true, Description: "Limit in MB/s.", Validators: []validator.Int64{int64validator.Between(1, 100000)}},
					"queues":    schema.Int64Attribute{Optional: true, Description: "virtio only.", Validators: []validator.Int64{int64validator.Between(1, 64)}},
				}}},
			"cdrom": schema.StringAttribute{Optional: true, Description: "Id of an iso image to insert."},
			"cloud_init": schema.SingleNestedAttribute{Optional: true,
				Description: "The NoCloud seed: a cloud-config, or a Talos machine configuration. Never stored in the state nor in the plan, so a change is sent only when version changes too, and the VM must then stop.",
				Attributes: map[string]schema.Attribute{
					"user_data":      seed(true, 524288, "cloud-config or Talos machine configuration."),
					"network_config": seed(false, 65536, "network-config, version 1 or 2. Absent: DHCP."),
					"meta_data":      seed(false, 65536, "meta-data. Absent: the id and the name of the VM."),
					"version":        schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(1), Description: "Change it to send the seed again."},
				}},
			"os_type":        choice("linux", "Changing it replaces the VM.", "linux", "windows-11", "windows-10", "other"),
			"machine":        choice("q35", "Changing it replaces the VM.", "q35", "i440fx"),
			"firmware":       choice("bios", "Changing it replaces the VM.", "bios", "uefi"),
			"secure_boot":    flag(false, "Needs firmware = \"uefi\". Changing it replaces the VM."),
			"tpm":            flag(false, "A TPM 2.0. Changing it replaces the VM."),
			"serial_console": flag(false, "A serial port, used as the display. Changing it replaces the VM."),
			"rng":            flag(true, "A VirtIO random number generator. Changing it replaces the VM."),
			"watchdog": schema.StringAttribute{Optional: true, Description: "What a frozen system triggers. Changing it replaces the VM.",
				Validators: []validator.String{stringvalidator.OneOf("reset", "shutdown", "poweroff")}},
			"boot_order": schema.ListAttribute{Optional: true, Computed: true, ElementType: types.StringType, Description: "Order in which the devices are tried. Changing it replaces the VM.",
				Default: listdefault.StaticValue(types.ListValueMust(types.StringType, []attr.Value{types.StringValue("disk"), types.StringValue("cdrom")})),
				Validators: []validator.List{listvalidator.SizeBetween(1, 3), listvalidator.UniqueValues(),
					listvalidator.ValueStringsAre(stringvalidator.OneOf("disk", "cdrom", "network"))}},
			"guest_agent": flag(true, "The system runs the QEMU guest agent. Set it to false when it does not: a clean shutdown would wait for it."),
			"on_boot":     flag(false, "Started with its host."),
			"protected":   flag(false, "The VM and its disks cannot be deleted while this is on."),
			"started":     flag(true, "Whether the VM runs."),
			"allow_stopping_for_update": flag(false,
				"Lets an update shut the VM down and start it again when a change needs it. Otherwise a change of CPU or memory waits for its next stop, and the others are refused."),
			"restart_required": schema.BoolAttribute{Computed: true, Description: "A change waits for the next stop and start."},
		},
	}
}
