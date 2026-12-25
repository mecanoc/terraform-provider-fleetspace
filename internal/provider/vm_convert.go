package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/mecanoc/terraform-provider-fleetspace/internal/client"
)

func object[T any](ctx context.Context, o types.Object, d *diag.Diagnostics) T {
	var out T
	if !o.IsNull() && !o.IsUnknown() {
		d.Append(o.As(ctx, &out, basetypes.ObjectAsOptions{})...)
	}
	return out
}

func elements[T any](ctx context.Context, m types.Map, d *diag.Diagnostics) map[string]T {
	out := map[string]T{}
	if !m.IsNull() && !m.IsUnknown() {
		d.Append(m.ElementsAs(ctx, &out, false)...)
	}
	return out
}

func toObject(ctx context.Context, t map[string]attr.Type, v any, d *diag.Diagnostics) types.Object {
	o, dd := types.ObjectValueFrom(ctx, t, v)
	d.Append(dd...)
	return o
}

func toMap(ctx context.Context, t map[string]attr.Type, v any, d *diag.Diagnostics) types.Map {
	m, dd := types.MapValueFrom(ctx, types.ObjectType{AttrTypes: t}, v)
	d.Append(dd...)
	return m
}

func sortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// optString and optInt give nil for null and unknown: the API then applies its default.
func optString(v types.String) *string {
	if v.IsUnknown() {
		return nil
	}
	return v.ValueStringPointer()
}

func optInt(v types.Int64) *int64 {
	if v.IsUnknown() {
		return nil
	}
	return v.ValueInt64Pointer()
}

func backupPlan(v types.String) *string {
	if v.ValueString() == noBackup {
		return nil
	}
	return v.ValueStringPointer()
}

func diskCreate(d diskModel) client.DiskCreate {
	out := client.DiskCreate{Image: optString(d.Image), SizeGiB: optInt(d.SizeGiB), Storage: optString(d.Storage),
		Bus: d.Bus.ValueString(), Discard: d.Discard.ValueBool(), SSD: d.SSD.ValueBool(), Cache: d.Cache.ValueString(),
		Backup: d.Backup.ValueBool(), IOPS: optInt(d.IOPS), MBps: optInt(d.MBps)}
	if !d.IOThread.IsUnknown() {
		out.IOThread = d.IOThread.ValueBoolPointer()
	}
	return out
}

func nicCreate(n nicModel) client.NICCreate {
	return client.NICCreate{Network: optString(n.Network), Model: n.Model.ValueString(), MAC: optString(n.MAC),
		Connected: n.Connected.ValueBool(), RateMBps: optInt(n.RateMBps), Queues: optInt(n.Queues)}
}

func seedOf(c cloudInitModel) client.CloudInit {
	return client.CloudInit{UserData: c.UserData.ValueString(), NetworkConfig: optString(c.NetworkConfig), MetaData: optString(c.MetaData)}
}

func stringsOf(ctx context.Context, v interface {
	ElementsAs(context.Context, any, bool) diag.Diagnostics
}, d *diag.Diagnostics) []string {
	out := []string{}
	d.Append(v.ElementsAs(ctx, &out, false)...)
	return out
}

var deviceID = regexp.MustCompile(`^([a-z]+)(\d+)$`)

func splitID(id string) (string, int) {
	m := deviceID.FindStringSubmatch(id)
	if m == nil {
		return id, 0
	}
	n, _ := strconv.Atoi(m[2])
	return m[1], n
}

func byDevice(a, b string) int {
	pa, na := splitID(a)
	pb, nb := splitID(b)
	if pa != pb {
		return strings.Compare(pa, pb)
	}
	return na - nb
}

// assignDisks finds which disk of the new VM is which: the API answers only ids.
// Disks are numbered in the order they were asked for, per bus, the boot disk first.
func assignDisks(boot *diskModel, data map[string]diskModel, got []client.Disk) error {
	got = slices.Clone(got)
	slices.SortFunc(got, func(a, b client.Disk) int { return byDevice(a.ID, b.ID) })
	used := map[string]bool{}
	for _, g := range got {
		if g.Boot {
			boot.ID = types.StringValue(g.ID)
			used[g.ID] = true
		}
	}
	if boot.ID.IsUnknown() || boot.ID.IsNull() {
		return fmt.Errorf("the API names no boot disk")
	}
	for _, k := range sortedKeys(data) {
		d := data[k]
		found := false
		for _, g := range got {
			bus, _ := splitID(g.ID)
			if used[g.ID] || bus != d.Bus.ValueString() || (!d.SizeGiB.IsUnknown() && d.SizeGiB.ValueInt64() != g.SizeGiB) {
				continue
			}
			d.ID, used[g.ID], found = types.StringValue(g.ID), true, true
			break
		}
		if !found {
			return fmt.Errorf("no disk of the VM matches data_disks[%q]", k)
		}
		data[k] = d
	}
	return nil
}

func assignNICs(want map[string]nicModel, got []client.NIC) error {
	got = slices.Clone(got)
	slices.SortFunc(got, func(a, b client.NIC) int { return byDevice(a.ID, b.ID) })
	used := map[string]bool{}
	// Cards with a chosen address first: the address is a sure sign.
	for _, byMAC := range []bool{true, false} {
		for _, k := range sortedKeys(want) {
			n := want[k]
			chosen := !n.MAC.IsUnknown() && !n.MAC.IsNull()
			if chosen != byMAC {
				continue
			}
			found := false
			for _, g := range got {
				if used[g.ID] || (chosen && !strings.EqualFold(g.MAC, n.MAC.ValueString())) {
					continue
				}
				n.ID, used[g.ID], found = types.StringValue(g.ID), true, true
				break
			}
			if !found {
				return fmt.Errorf("no card of the VM matches nics[%q]", k)
			}
			want[k] = n
		}
	}
	return nil
}

// refresh writes in m everything the API returns. What it never returns (the
// options of a disk, the machine type…) stays as it is.
//
// With adopt, disks and cards made outside Terraform enter the state under
// their id, so that the plan shows them.
func refresh(ctx context.Context, m *vmModel, vm *client.VM, adopt bool, d *diag.Diagnostics) {
	m.ID = types.StringValue(vm.ID)
	m.VMID = types.Int64PointerValue(vm.VMID)
	m.Name = types.StringValue(vm.Name)
	m.Description = types.StringValue(vm.Description)
	tags, dd := types.SetValueFrom(ctx, types.StringType, vm.Tags)
	d.Append(dd...)
	m.Tags = tags
	m.BackupPlan = types.StringValue(noBackup)
	if vm.BackupPlan != nil {
		m.BackupPlan = types.StringValue(*vm.BackupPlan)
	}
	cpu := object[cpuModel](ctx, m.CPU, d)
	cpu.Cores, cpu.Sockets, cpu.Type = types.Int64Value(vm.CPU.Cores), types.Int64Value(vm.CPU.Sockets), types.StringValue(vm.CPU.Type)
	m.CPU = toObject(ctx, cpuTypes, cpu, d)
	m.MemoryMiB = types.Int64Value(vm.MemoryMiB)
	m.BalloonMiB = types.Int64PointerValue(vm.BalloonMiB)
	m.CDROM = types.StringPointerValue(vm.CDROM)
	m.GuestAgent = types.BoolValue(vm.GuestAgent)
	m.OnBoot = types.BoolValue(vm.OnBoot)
	m.Protected = types.BoolValue(vm.Protected)
	m.RestartRequired = types.BoolValue(vm.RestartRequired)
	switch vm.Power {
	case "running":
		m.Started = types.BoolValue(true)
	case "stopped":
		m.Started = types.BoolValue(false)
	default: // paused or unknown: no conclusion
		if m.Started.IsNull() || m.Started.IsUnknown() {
			m.Started = types.BoolValue(true)
		}
	}
	if !vm.CloudInit {
		m.CloudInit = types.ObjectNull(cloudInitTypes)
	}

	boot := object[diskModel](ctx, m.BootDisk, d)
	data := elements[diskModel](ctx, m.DataDisks, d)
	disks := map[string]client.Disk{}
	for _, g := range vm.Disks {
		disks[g.ID] = g
		if g.Boot {
			bus, _ := splitID(g.ID)
			boot.ID, boot.SizeGiB, boot.Storage, boot.Bus = types.StringValue(g.ID), types.Int64Value(g.SizeGiB), types.StringValue(g.Storage), types.StringValue(bus)
			delete(disks, g.ID)
		}
	}
	for k, v := range data {
		g, ok := disks[v.ID.ValueString()]
		if !ok {
			delete(data, k)
			continue
		}
		v.SizeGiB, v.Storage = types.Int64Value(g.SizeGiB), types.StringValue(g.Storage)
		data[k] = v
		delete(disks, g.ID)
	}
	if adopt {
		for id, g := range disks {
			bus, _ := splitID(id)
			if bus == "scsi" || bus == "virtio" || bus == "sata" {
				data[id] = diskModel{ID: types.StringValue(id), SizeGiB: types.Int64Value(g.SizeGiB), Storage: types.StringValue(g.Storage), Bus: types.StringValue(bus)}
			}
		}
	}
	m.BootDisk = toObject(ctx, diskTypes, boot, d)
	if len(data) > 0 || !m.DataDisks.IsNull() {
		m.DataDisks = toMap(ctx, diskTypes, data, d)
	} else {
		m.DataDisks = types.MapNull(types.ObjectType{AttrTypes: diskTypes})
	}

	nics := elements[nicModel](ctx, m.NICs, d)
	cards := map[string]client.NIC{}
	for _, g := range vm.NICs {
		cards[g.ID] = g
	}
	for k, v := range nics {
		g, ok := cards[v.ID.ValueString()]
		if !ok {
			delete(nics, k)
			continue
		}
		v.Network, v.Model, v.Connected = types.StringPointerValue(g.Network), types.StringValue(g.Model), types.BoolValue(g.Connected)
		if !strings.EqualFold(v.MAC.ValueString(), g.MAC) { // keep the case of the configuration
			v.MAC = types.StringValue(g.MAC)
		}
		nics[k] = v
		delete(cards, g.ID)
	}
	if adopt {
		for id, g := range cards {
			nics[id] = nicModel{ID: types.StringValue(id), Network: types.StringPointerValue(g.Network), Model: types.StringValue(g.Model), MAC: types.StringValue(g.MAC), Connected: types.BoolValue(g.Connected)}
		}
	}
	m.NICs = toMap(ctx, nicTypes, nics, d)
}
