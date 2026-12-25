package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func (r *vmResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m vmModel
	d := &resp.Diagnostics
	d.Append(req.Config.Get(ctx, &m)...)
	if d.HasError() {
		return
	}
	if m.SecureBoot.ValueBool() && !m.Firmware.IsUnknown() && m.Firmware.ValueString() != "uefi" {
		d.AddAttributeError(path.Root("secure_boot"), "Secure Boot needs UEFI", "Set firmware = \"uefi\".")
	}
	if !m.BalloonMiB.IsNull() && !m.BalloonMiB.IsUnknown() && !m.MemoryMiB.IsUnknown() && m.BalloonMiB.ValueInt64() > m.MemoryMiB.ValueInt64() {
		d.AddAttributeError(path.Root("balloon_mib"), "balloon_mib is above memory_mib", "It is the memory the VM may be brought down to.")
	}
	check := func(p path.Path, v diskModel) {
		if v.Image.IsNull() && v.SizeGiB.IsNull() {
			d.AddAttributeError(p.AtName("size_gib"), "Missing size", "An empty disk needs size_gib.")
		}
		bus := v.Bus.ValueString()
		if v.SSD.ValueBool() && bus == "virtio" {
			d.AddAttributeError(p.AtName("ssd"), "ssd does not go with virtio", "Use scsi or sata.")
		}
		if v.IOThread.ValueBool() && bus == "sata" {
			d.AddAttributeError(p.AtName("iothread"), "iothread does not go with sata", "Use scsi or virtio.")
		}
	}
	if !m.BootDisk.IsUnknown() {
		check(path.Root("boot_disk"), object[diskModel](ctx, m.BootDisk, d))
	}
	if !m.DataDisks.IsUnknown() {
		for k, v := range m.DataDisks.Elements() {
			if o, ok := v.(types.Object); ok && !o.IsUnknown() && !o.IsNull() {
				check(path.Root("data_disks").AtMapKey(k), object[diskModel](ctx, o, d))
			}
		}
	}
	if !m.NICs.IsUnknown() {
		for k, v := range m.NICs.Elements() {
			o, ok := v.(types.Object)
			if !ok || o.IsUnknown() || o.IsNull() {
				continue
			}
			n := object[nicModel](ctx, o, d)
			if !n.Queues.IsNull() && !n.Model.IsNull() && !n.Model.IsUnknown() && n.Model.ValueString() != "virtio" {
				d.AddAttributeError(path.Root("nics").AtMapKey(k).AtName("queues"), "queues needs a virtio card", "Remove it, or use model = \"virtio\".")
			}
		}
	}
}

// diskChanges lists what differs and cannot change in place.
// A disk just imported has no known options: those of the configuration are taken as they are.
func diskChanges(prior, plan diskModel) []string {
	pairs := []struct {
		name string
		a, b attr.Value
	}{{"storage", prior.Storage, plan.Storage}, {"bus", prior.Bus, plan.Bus}}
	if !prior.Cache.IsNull() {
		pairs = append(pairs, []struct {
			name string
			a, b attr.Value
		}{{"image", prior.Image, plan.Image}, {"discard", prior.Discard, plan.Discard}, {"ssd", prior.SSD, plan.SSD},
			{"iothread", prior.IOThread, plan.IOThread}, {"cache", prior.Cache, plan.Cache}, {"backup", prior.Backup, plan.Backup},
			{"iops", prior.IOPS, plan.IOPS}, {"mbps", prior.MBps, plan.MBps}}...)
	}
	var out []string
	for _, p := range pairs {
		if !p.a.Equal(p.b) {
			out = append(out, p.name)
		}
	}
	return out
}

func checkGrow(p path.Path, prior, plan diskModel, d *diag.Diagnostics) {
	if !plan.SizeGiB.IsUnknown() && plan.SizeGiB.ValueInt64() < prior.SizeGiB.ValueInt64() {
		d.AddAttributeError(p.AtName("size_gib"), "A disk only grows",
			fmt.Sprintf("It has %d GiB, the configuration asks for %d.", prior.SizeGiB.ValueInt64(), plan.SizeGiB.ValueInt64()))
	}
}

func nicRecreated(prior, plan nicModel) bool {
	return !prior.Model.Equal(plan.Model) || !prior.Queues.Equal(plan.Queues) ||
		plan.MAC.IsUnknown() || !strings.EqualFold(prior.MAC.ValueString(), plan.MAC.ValueString())
}

func seedChanged(prior, plan types.Object) bool {
	if prior.IsNull() != plan.IsNull() {
		return true
	}
	if plan.IsNull() {
		return false
	}
	return plan.IsUnknown() || !prior.Attributes()["version"].Equal(plan.Attributes()["version"])
}

func (r *vmResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return // destruction or creation
	}
	var prior, plan vmModel
	d := &resp.Diagnostics
	d.Append(req.State.Get(ctx, &prior)...)
	d.Append(req.Plan.Get(ctx, &plan)...)
	if d.HasError() {
		return
	}

	// 1. What only a new VM can change.
	if !prior.OSType.IsNull() { // null: just imported, the API does not tell these
		for name, v := range map[string][2]attr.Value{
			"os_type": {prior.OSType, plan.OSType}, "machine": {prior.Machine, plan.Machine}, "firmware": {prior.Firmware, plan.Firmware},
			"secure_boot": {prior.SecureBoot, plan.SecureBoot}, "tpm": {prior.TPM, plan.TPM}, "serial_console": {prior.SerialConsole, plan.SerialConsole},
			"rng": {prior.RNG, plan.RNG}, "watchdog": {prior.Watchdog, plan.Watchdog}, "boot_order": {prior.BootOrder, plan.BootOrder},
		} {
			if !v[0].Equal(v[1]) {
				resp.RequiresReplace = append(resp.RequiresReplace, path.Root(name))
			}
		}
		if a, b := object[cpuModel](ctx, prior.CPU, d), object[cpuModel](ctx, plan.CPU, d); !a.NUMA.IsNull() && !a.NUMA.Equal(b.NUMA) {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root("cpu").AtName("numa"))
		}
	}
	bootPath := path.Root("boot_disk")
	bootPrior, bootPlan := object[diskModel](ctx, prior.BootDisk, d), object[diskModel](ctx, plan.BootDisk, d)
	for _, name := range diskChanges(bootPrior, bootPlan) {
		resp.RequiresReplace = append(resp.RequiresReplace, bootPath.AtName(name))
	}
	if len(resp.RequiresReplace) > 0 || d.HasError() {
		return
	}
	checkGrow(bootPath, bootPrior, bootPlan, d)

	// 2. Data disks: nothing destroys data without a clear word.
	var needStop []string
	dataPrior, dataPlan := elements[diskModel](ctx, prior.DataDisks, d), elements[diskModel](ctx, plan.DataDisks, d)
	for _, k := range sortedKeys(dataPrior) {
		p := path.Root("data_disks").AtMapKey(k)
		next, kept := dataPlan[k]
		if !kept {
			needStop = append(needStop, "deleting data_disks["+k+"]")
			d.AddAttributeWarning(path.Root("data_disks"), fmt.Sprintf("The disk %q (%s, %d GiB) will be deleted", k, dataPrior[k].ID.ValueString(), dataPrior[k].SizeGiB.ValueInt64()),
				"Its data will be lost.")
			continue
		}
		if names := diskChanges(dataPrior[k], next); len(names) > 0 {
			d.AddAttributeError(p, "This disk cannot change in place",
				"Changed: "+strings.Join(names, ", ")+". To replace it and lose its data, give it another name in data_disks. Otherwise restore these values.")
		}
		checkGrow(p, dataPrior[k], next, d)
	}

	// 3. Cards are replaced in place: their id is then not known yet.
	nicsPrior, nicsPlan := elements[nicModel](ctx, prior.NICs, d), elements[nicModel](ctx, plan.NICs, d)
	for k, next := range nicsPlan {
		if old, ok := nicsPrior[k]; ok && nicRecreated(old, next) {
			d.Append(resp.Plan.SetAttribute(ctx, path.Root("nics").AtMapKey(k).AtName("id"), types.StringUnknown())...)
		}
	}

	// 4. What needs a stopped VM.
	if seedChanged(prior.CloudInit, plan.CloudInit) {
		needStop = append(needStop, "changing cloud_init")
	}
	allow := plan.AllowStop.ValueBool()
	if len(needStop) > 0 && prior.Started.ValueBool() && plan.Started.ValueBool() && !allow {
		d.AddError("This change needs the VM stopped",
			"Reason: "+strings.Join(needStop, ", ")+". Set allow_stopping_for_update = true to let the provider shut it down and start it again, or stop it first.")
	}
	if (!prior.CPU.Equal(plan.CPU) || !prior.MemoryMiB.Equal(plan.MemoryMiB)) && prior.Started.ValueBool() && plan.Started.ValueBool() {
		if allow {
			d.AddWarning("The VM may be shut down and started again", "Its CPU or its memory changes.")
		} else {
			d.AddWarning("The change of CPU or memory may wait for the next stop and start",
				"Until then both the old and the new values count in the quotas. allow_stopping_for_update = true applies it at once.")
		}
	}
}
