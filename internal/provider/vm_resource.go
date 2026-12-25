package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/mecanoc/terraform-provider-fleetspace/internal/client"
)

type vmResource struct{ data *providerData }

var (
	_ resource.ResourceWithModifyPlan     = (*vmResource)(nil)
	_ resource.ResourceWithImportState    = (*vmResource)(nil)
	_ resource.ResourceWithValidateConfig = (*vmResource)(nil)
)

func newVMResource() resource.Resource { return &vmResource{} }

func (r *vmResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vm"
}

func (r *vmResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = vmSchema()
}

func (r *vmResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = fromProviderData(req.ProviderData, &resp.Diagnostics)
}

func (r *vmResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *vmResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, cfg vmModel
	d := &resp.Diagnostics
	d.Append(req.Plan.Get(ctx, &plan)...)
	d.Append(req.Config.Get(ctx, &cfg)...) // the only place that holds the write-only values
	if d.HasError() {
		return
	}
	cpu := object[cpuModel](ctx, plan.CPU, d)
	boot := object[diskModel](ctx, plan.BootDisk, d)
	data := elements[diskModel](ctx, plan.DataDisks, d)
	nics := elements[nicModel](ctx, plan.NICs, d)
	body := client.VMCreate{
		Name: plan.Name.ValueString(), Description: plan.Description.ValueString(), Tags: stringsOf(ctx, plan.Tags, d),
		BackupPlan: backupPlan(plan.BackupPlan), MemoryMiB: plan.MemoryMiB.ValueInt64(), BalloonMiB: optInt(plan.BalloonMiB),
		CPU:   client.CPUSpec{Cores: cpu.Cores.ValueInt64(), Sockets: cpu.Sockets.ValueInt64(), Type: optString(cpu.Type), NUMA: cpu.NUMA.ValueBool()},
		Disks: []client.DiskCreate{diskCreate(boot)}, NICs: []client.NICCreate{}, CDROM: optString(plan.CDROM),
		OSType: plan.OSType.ValueString(), Machine: plan.Machine.ValueString(), Firmware: plan.Firmware.ValueString(),
		SecureBoot: plan.SecureBoot.ValueBool(), TPM: plan.TPM.ValueBool(), GuestAgent: plan.GuestAgent.ValueBool(),
		SerialConsole: plan.SerialConsole.ValueBool(), RNG: plan.RNG.ValueBool(), Watchdog: optString(plan.Watchdog),
		Boot: stringsOf(ctx, plan.BootOrder, d), OnBoot: plan.OnBoot.ValueBool(), Protected: plan.Protected.ValueBool(), Start: plan.Started.ValueBool(),
	}
	for _, k := range sortedKeys(data) {
		body.Disks = append(body.Disks, diskCreate(data[k]))
	}
	for _, k := range sortedKeys(nics) {
		body.NICs = append(body.NICs, nicCreate(nics[k]))
	}
	if !cfg.CloudInit.IsNull() {
		seed := seedOf(object[cloudInitModel](ctx, cfg.CloudInit, d))
		body.CloudInit = &seed
	}
	if d.HasError() {
		return
	}

	op, err := r.data.client.CreateVM(ctx, body)
	if err != nil {
		if client.HasCode(err, "name_taken") {
			d.AddError("Cannot create the VM "+body.Name, err.Error()+"\n\nIf an interrupted apply left it there, take it back with: terraform import ADDRESS vm-ID")
			return
		}
		d.AddError("Cannot create the VM "+body.Name, err.Error())
		return
	}
	id := *op.VM
	// Recorded at once: an interruption from here on leaves a tainted VM, never a lost one.
	d.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	if d.HasError() {
		return
	}
	if err := r.data.client.Wait(ctx, op); err != nil {
		d.AddError("Cannot create the VM "+body.Name, err.Error())
		if _, gerr := r.data.client.GetVM(ctx, id); errors.Is(gerr, client.ErrNotFound) {
			resp.State.RemoveResource(ctx) // nothing was made
		}
		return
	}
	vm, err := r.data.client.GetVM(ctx, id)
	if err != nil {
		d.AddError("Cannot read the VM just created", err.Error())
		return
	}
	if err := assignDisks(&boot, data, vm.Disks); err != nil {
		d.AddError("Cannot recognise the disks of the VM", err.Error())
		return
	}
	if err := assignNICs(nics, vm.NICs); err != nil {
		d.AddError("Cannot recognise the cards of the VM", err.Error())
		return
	}
	started := plan.Started
	plan.BootDisk = toObject(ctx, diskTypes, boot, d)
	if !plan.DataDisks.IsNull() {
		plan.DataDisks = toMap(ctx, diskTypes, data, d)
	}
	plan.NICs = toMap(ctx, nicTypes, nics, d)
	refresh(ctx, &plan, vm, false, d)
	plan.Started = started // a system that is still starting is not a drift
	d.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vmResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m vmModel
	d := &resp.Diagnostics
	d.Append(req.State.Get(ctx, &m)...)
	if d.HasError() {
		return
	}
	vm, err := r.data.client.GetVM(ctx, m.ID.ValueString())
	if errors.Is(err, client.ErrNotFound) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		d.AddError("Cannot read the VM", err.Error())
		return
	}
	if m.Name.IsNull() && vm.CloudInit { // import: the seed is there, its content is never told
		m.CloudInit = toObject(ctx, cloudInitTypes, cloudInitModel{Version: types.Int64Value(1)}, d)
	}
	if vm.State == "error" {
		d.AddWarning("The VM "+vm.Name+" is in state error", "Its creation stopped half-way. It counts in the quotas: replace it, or delete it.")
	}
	refresh(ctx, &m, vm, true, d)
	d.Append(resp.State.Set(ctx, &m)...)
}

// update carries one update. cur is what is true now: it is saved after every
// step, so that a failure half-way loses nothing.
type update struct {
	ctx  context.Context
	c    *client.Client
	id   string
	cur  vmModel
	d    *diag.Diagnostics
	save func(*vmModel) diag.Diagnostics
}

// do runs one step and records the outcome.
func (u *update) do(what string, step func() error, record func(vm *client.VM)) bool {
	if u.d.HasError() {
		return false
	}
	if err := step(); err != nil {
		u.d.AddError("Cannot "+what, err.Error())
		return false
	}
	vm, err := u.c.GetVM(u.ctx, u.id)
	if err != nil {
		u.d.AddError("Cannot read the VM after: "+what, err.Error())
		return false
	}
	if record != nil {
		record(vm)
	}
	refresh(u.ctx, &u.cur, vm, false, u.d)
	u.d.Append(u.save(&u.cur)...)
	return !u.d.HasError()
}

func (u *update) setDisk(k string, v *diskModel) {
	m := elements[diskModel](u.ctx, u.cur.DataDisks, u.d)
	if v == nil {
		delete(m, k)
	} else {
		m[k] = *v
	}
	u.cur.DataDisks = toMap(u.ctx, diskTypes, m, u.d)
}

func (u *update) setNIC(k string, v *nicModel) {
	m := elements[nicModel](u.ctx, u.cur.NICs, u.d)
	if v == nil {
		delete(m, k)
	} else {
		m[k] = *v
	}
	u.cur.NICs = toMap(u.ctx, nicTypes, m, u.d)
}

func (r *vmResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior, plan, cfg vmModel
	d := &resp.Diagnostics
	d.Append(req.State.Get(ctx, &prior)...)
	d.Append(req.Plan.Get(ctx, &plan)...)
	d.Append(req.Config.Get(ctx, &cfg)...)
	if d.HasError() {
		return
	}
	u := &update{ctx: ctx, c: r.data.client, id: prior.ID.ValueString(), cur: prior, d: d,
		save: func(m *vmModel) diag.Diagnostics { return resp.State.Set(ctx, m) }}

	// Settings of the VM. Protection is lifted first, and put on last.
	patch := settingsPatch(ctx, prior, plan, d)
	protectLast := false
	if v, ok := patch["protected"]; ok && v == true {
		protectLast = true
		delete(patch, "protected")
	}
	if len(patch) > 0 {
		u.do("change the VM", func() error { return u.c.UpdateVM(ctx, u.id, patch) }, nil)
	}

	r.updateDisks(u, prior, plan)
	r.updateNICs(u, prior, plan)
	if !prior.CDROM.Equal(plan.CDROM) {
		u.do("change the CD-ROM", func() error { return u.c.SetCDROM(ctx, u.id, optString(plan.CDROM)) }, nil)
	}
	r.updateStopped(u, prior, plan, cfg)
	if protectLast {
		u.do("protect the VM", func() error { return u.c.UpdateVM(ctx, u.id, client.Patch{"protected": true}) }, nil)
	}
	if d.HasError() {
		return
	}

	// Everything went through: the options the API never returns now follow the plan.
	vm, err := u.c.GetVM(ctx, u.id)
	if err != nil {
		d.AddError("Cannot read the VM", err.Error())
		return
	}
	final := plan
	final.BootDisk = mergeBoot(ctx, u.cur.BootDisk, plan.BootDisk, d)
	if !plan.DataDisks.IsNull() {
		ids := elements[diskModel](ctx, u.cur.DataDisks, d)
		out := elements[diskModel](ctx, plan.DataDisks, d)
		for k, v := range out {
			v.ID = ids[k].ID
			out[k] = v
		}
		final.DataDisks = toMap(ctx, diskTypes, out, d)
	}
	ids := elements[nicModel](ctx, u.cur.NICs, d)
	out := elements[nicModel](ctx, plan.NICs, d)
	for k, v := range out {
		v.ID = ids[k].ID
		if v.MAC.IsUnknown() {
			v.MAC = ids[k].MAC
		}
		out[k] = v
	}
	final.NICs = toMap(ctx, nicTypes, out, d)
	refresh(ctx, &final, vm, false, d)
	final.Started = plan.Started
	if vm.RestartRequired {
		d.AddWarning("The VM "+vm.Name+" must be stopped and started", "A change of this apply waits for it. A reboot from inside the system is not enough.")
	}
	d.Append(resp.State.Set(ctx, &final)...)
}

func mergeBoot(ctx context.Context, cur, plan types.Object, d *diag.Diagnostics) types.Object {
	c, p := object[diskModel](ctx, cur, d), object[diskModel](ctx, plan, d)
	p.ID = c.ID
	return toObject(ctx, diskTypes, p, d)
}

func settingsPatch(ctx context.Context, prior, plan vmModel, d *diag.Diagnostics) client.Patch {
	p := client.Patch{}
	if !prior.Name.Equal(plan.Name) {
		p["name"] = plan.Name.ValueString()
	}
	if !prior.Description.Equal(plan.Description) {
		p["description"] = plan.Description.ValueString()
	}
	if !prior.Tags.Equal(plan.Tags) {
		p["tags"] = stringsOf(ctx, plan.Tags, d)
	}
	if !prior.BackupPlan.Equal(plan.BackupPlan) {
		p["backup_plan"] = backupPlan(plan.BackupPlan)
	}
	if !prior.MemoryMiB.Equal(plan.MemoryMiB) {
		p["memory_mib"] = plan.MemoryMiB.ValueInt64()
	}
	if !prior.BalloonMiB.Equal(plan.BalloonMiB) {
		p["balloon_mib"] = plan.BalloonMiB.ValueInt64Pointer()
	}
	a, b := object[cpuModel](ctx, prior.CPU, d), object[cpuModel](ctx, plan.CPU, d)
	cpu := client.Patch{}
	if !a.Cores.Equal(b.Cores) {
		cpu["cores"] = b.Cores.ValueInt64()
	}
	if !a.Sockets.Equal(b.Sockets) {
		cpu["sockets"] = b.Sockets.ValueInt64()
	}
	if !b.Type.IsUnknown() && !a.Type.Equal(b.Type) {
		cpu["type"] = b.Type.ValueString()
	}
	if len(cpu) > 0 {
		p["cpu"] = cpu
	}
	for name, v := range map[string][2]types.Bool{"guest_agent": {prior.GuestAgent, plan.GuestAgent},
		"on_boot": {prior.OnBoot, plan.OnBoot}, "protected": {prior.Protected, plan.Protected}} {
		if !v[0].Equal(v[1]) {
			p[name] = v[1].ValueBool()
		}
	}
	return p
}

// updateDisks grows and adds disks: both work on a running VM.
func (r *vmResource) updateDisks(u *update, prior, plan vmModel) {
	a, b := object[diskModel](u.ctx, prior.BootDisk, u.d), object[diskModel](u.ctx, plan.BootDisk, u.d)
	grow := func(id string, from, to types.Int64) {
		if !to.IsUnknown() && to.ValueInt64() > from.ValueInt64() {
			u.do("grow the disk "+id, func() error { return u.c.ResizeDisk(u.ctx, u.id, id, to.ValueInt64()) }, nil)
		}
	}
	grow(a.ID.ValueString(), a.SizeGiB, b.SizeGiB)
	have, want := elements[diskModel](u.ctx, prior.DataDisks, u.d), elements[diskModel](u.ctx, plan.DataDisks, u.d)
	for _, k := range sortedKeys(want) {
		if old, ok := have[k]; ok {
			grow(old.ID.ValueString(), old.SizeGiB, want[k].SizeGiB)
			continue
		}
		var before map[string]bool
		u.do(fmt.Sprintf("add the disk %q", k), func() error {
			vm, err := u.c.GetVM(u.ctx, u.id)
			if err != nil {
				return err
			}
			before = map[string]bool{}
			for _, g := range vm.Disks {
				before[g.ID] = true
			}
			return u.c.AddDisk(u.ctx, u.id, diskCreate(want[k]))
		}, func(vm *client.VM) {
			for _, g := range vm.Disks {
				if bus, _ := splitID(g.ID); !before[g.ID] && bus == want[k].Bus.ValueString() {
					v := want[k]
					v.ID, v.SizeGiB, v.Storage = types.StringValue(g.ID), types.Int64Value(g.SizeGiB), types.StringValue(g.Storage)
					u.setDisk(k, &v)
					return
				}
			}
			u.d.AddError("Cannot recognise the disk just added", fmt.Sprintf("data_disks[%q] was added, but the VM shows no new disk.", k))
		})
	}
}

func (r *vmResource) updateNICs(u *update, prior, plan vmModel) {
	have, want := elements[nicModel](u.ctx, prior.NICs, u.d), elements[nicModel](u.ctx, plan.NICs, u.d)
	remove := func(k string) bool {
		return u.do(fmt.Sprintf("remove the card %q", k), func() error {
			err := u.c.DeleteNIC(u.ctx, u.id, have[k].ID.ValueString())
			if errors.Is(err, client.ErrNotFound) {
				return nil
			}
			return err
		}, func(*client.VM) { u.setNIC(k, nil) })
	}
	for _, k := range sortedKeys(have) {
		if _, ok := want[k]; !ok {
			remove(k)
		}
	}
	for _, k := range sortedKeys(want) {
		old, exists := have[k]
		next := want[k]
		if exists && !nicRecreated(old, next) {
			p := client.Patch{}
			if !next.Network.IsUnknown() && !old.Network.Equal(next.Network) {
				p["network"] = next.Network.ValueStringPointer()
			}
			if !old.Connected.Equal(next.Connected) {
				p["connected"] = next.Connected.ValueBool()
			}
			if !old.RateMBps.Equal(next.RateMBps) {
				p["rate_mbps"] = next.RateMBps.ValueInt64Pointer()
			}
			if len(p) > 0 {
				u.do(fmt.Sprintf("change the card %q", k), func() error { return u.c.UpdateNIC(u.ctx, u.id, old.ID.ValueString(), p) },
					func(*client.VM) { v := next; v.ID = old.ID; u.setNIC(k, &v) })
			}
			continue
		}
		if exists && !remove(k) {
			return
		}
		var before map[string]bool
		u.do(fmt.Sprintf("add the card %q", k), func() error {
			vm, err := u.c.GetVM(u.ctx, u.id)
			if err != nil {
				return err
			}
			before = map[string]bool{}
			for _, g := range vm.NICs {
				before[g.ID] = true
			}
			return u.c.AddNIC(u.ctx, u.id, nicCreate(next))
		}, func(vm *client.VM) {
			for _, g := range vm.NICs {
				if !before[g.ID] {
					v := next
					v.ID, v.Network = types.StringValue(g.ID), types.StringPointerValue(g.Network)
					if v.MAC.IsUnknown() || v.MAC.IsNull() {
						v.MAC = types.StringValue(g.MAC)
					}
					u.setNIC(k, &v)
					return
				}
			}
			u.d.AddError("Cannot recognise the card just added", fmt.Sprintf("nics[%q] was added, but the VM shows no new card.", k))
		})
	}
}

// updateStopped groups what needs a stopped VM, so that it stops once at most.
func (r *vmResource) updateStopped(u *update, prior, plan, cfg vmModel) {
	if u.d.HasError() {
		return
	}
	ctx, c, id := u.ctx, u.c, u.id
	have, want := elements[diskModel](ctx, prior.DataDisks, u.d), elements[diskModel](ctx, plan.DataDisks, u.d)
	var gone []string
	for _, k := range sortedKeys(have) {
		if _, ok := want[k]; !ok {
			gone = append(gone, k)
		}
	}
	seed := seedChanged(prior.CloudInit, plan.CloudInit)
	vm, err := c.GetVM(ctx, id)
	if err != nil {
		u.d.AddError("Cannot read the VM", err.Error())
		return
	}
	run, allow := plan.Started.ValueBool(), plan.AllowStop.ValueBool()
	mustStop := len(gone) > 0 || seed
	stopped := vm.Power == "stopped"

	if !stopped && (!run || mustStop || (vm.RestartRequired && allow)) {
		if run && !allow { // the plan refused it already, unless the VM was started since
			u.d.AddError("This change needs the VM stopped", "Set allow_stopping_for_update = true, or stop it first.")
			return
		}
		stopped = u.do("shut the VM down", func() error {
			if err := c.Power(ctx, id, "shutdown"); err != nil && !client.HasCode(err, "wrong_power_state") {
				return err
			}
			return c.WaitPower(ctx, id, "stopped", r.data.shutdownTimeout)
		}, nil)
		if !stopped {
			return
		}
	}
	for _, k := range gone {
		u.do(fmt.Sprintf("delete the disk %q", k), func() error {
			err := c.DeleteDisk(ctx, id, have[k].ID.ValueString())
			if errors.Is(err, client.ErrNotFound) {
				return nil
			}
			return err
		}, func(*client.VM) { u.setDisk(k, nil) })
	}
	if seed {
		u.do("change the cloud-init seed", func() error {
			if plan.CloudInit.IsNull() {
				err := c.DeleteCloudInit(ctx, id)
				if errors.Is(err, client.ErrNotFound) {
					return nil
				}
				return err
			}
			return c.SetCloudInit(ctx, id, seedOf(object[cloudInitModel](ctx, cfg.CloudInit, u.d)))
		}, func(*client.VM) { u.cur.CloudInit = plan.CloudInit })
	}
	if run && stopped {
		// Tried even when a step above failed: an error must not leave the VM down.
		if err := c.Power(ctx, id, "start"); err != nil && !client.HasCode(err, "wrong_power_state") {
			u.d.AddError("Cannot start the VM", err.Error())
		}
	}
}

func (r *vmResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m vmModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.data.client.DeleteVM(ctx, m.ID.ValueString())
	if err == nil || errors.Is(err, client.ErrNotFound) {
		return
	}
	hint := ""
	if client.HasCode(err, "vm_protected") {
		hint = "\n\nSet protected = false and apply before deleting it."
	}
	resp.Diagnostics.AddError("Cannot delete the VM "+strings.TrimSpace(m.Name.ValueString()), err.Error()+hint)
}
