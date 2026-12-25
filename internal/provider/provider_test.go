package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/mecanoc/terraform-provider-fleetspace/internal/fakeapi"
)

// The tests drive the real terraform binary against the fake API.

var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"fleetspace": providerserver.NewProtocol6WithError(New("test")()),
}

func setup(t *testing.T) *fakeapi.API {
	t.Helper()
	if os.Getenv("TF_ACC_TERRAFORM_PATH") == "" && os.Getenv("TF_ACC") == "" {
		t.Skip("needs terraform: run with TF_ACC=1")
	}
	t.Setenv("TF_ACC", "1")
	api := fakeapi.New()
	t.Setenv("FLEETSPACE_ENDPOINT", api.Endpoint())
	t.Setenv("FLEETSPACE_TOKEN", fakeapi.Token)
	t.Setenv("FLEETSPACE_SPACE", fakeapi.Space)
	t.Setenv("FLEETSPACE_POLL_INTERVAL", "2ms")
	t.Cleanup(func() {
		api.Close()
		for _, c := range api.Contract {
			t.Errorf("breach of the contract: %s", c)
		}
		if len(api.VMs) > 0 || len(api.Images) > 0 {
			t.Errorf("left behind: %d VMs, %d images", len(api.VMs), len(api.Images))
		}
	})
	return api
}

func run(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: steps})
}

func vm(extra string) string {
	defaults := map[string]string{
		"name": `"demo-a"`, "backup_plan": `"none"`, "memory_mib": "4096", "cpu": "{ cores = 2 }",
		"boot_disk": "{ size_gib = 20 }", "nics": "{ main = {} }",
	}
	var b strings.Builder
	for k, v := range defaults {
		if !regexp.MustCompile(`(?m)^\s*` + k + `\s*=`).MatchString(extra) {
			fmt.Fprintf(&b, "  %s = %s\n", k, v)
		}
	}
	return "resource \"fleetspace_vm\" \"a\" {\n" + b.String() + extra + "\n}\n"
}

const addr = "fleetspace_vm.a"

func has(k, v string) resource.TestCheckFunc { return resource.TestCheckResourceAttr(addr, k, v) }

func action(a plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, a)}}
}

func only(api *fakeapi.API) *fakeapi.VM {
	for _, v := range api.VMs {
		return v
	}
	return nil
}

func check(api *fakeapi.API, f func(v *fakeapi.VM) error) resource.TestCheckFunc {
	return func(*terraform.State) (err error) {
		api.With(func() { err = f(only(api)) })
		return err
	}
}

func imageFile(t *testing.T, content string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "disk.qcow2")
	if err := os.WriteFile(f, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func image(file string) string {
	return fmt.Sprintf("resource \"fleetspace_image\" \"os\" {\n  name = \"talos\"\n  format = \"qcow2\"\n  source = %q\n}\n", file)
}

func TestSpace(t *testing.T) {
	setup(t)
	run(t, resource.TestStep{
		Config: `data "fleetspace_space" "me" {}`,
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr("data.fleetspace_space.me", "usage.memory_mib.limit", "49152"),
			resource.TestCheckResourceAttr("data.fleetspace_space.me", "networks.0.id", "workers")),
	})
}

func TestTalosNode(t *testing.T) {
	api := setup(t)
	file := imageFile(t, "one")
	node := vm(`
  boot_disk  = { image = fleetspace_image.os.id, size_gib = 40 }
  data_disks = { b = { size_gib = 10 }, a = { size_gib = 30 }, v = { size_gib = 5, bus = "virtio" } }
  nics       = { main = { mac = "bc:24:11:00:00:10" }, extra = { network = "other" } }
  tags       = ["demo-talos"]
  guest_agent = false
  cloud_init = { user_data = "s3cret-machine-config", network_config = "version: 2" }
`)
	run(t,
		resource.TestStep{
			Config: image(file) + node,
			Check: resource.ComposeAggregateTestCheckFunc(
				has("boot_disk.id", "scsi0"), has("data_disks.a.id", "scsi1"), has("data_disks.b.id", "scsi2"), has("data_disks.v.id", "virtio0"),
				has("nics.main.mac", "bc:24:11:00:00:10"), has("nics.main.id", "net1"), has("nics.extra.id", "net0"), has("cpu.type", "x86-64-v2-AES"),
				resource.TestCheckResourceAttr("fleetspace_image.os", "virtual_size_bytes", "4294967296"),
				check(api, func(v *fakeapi.VM) error {
					if v.Seeds[0]["user_data"] != "s3cret-machine-config" {
						return fmt.Errorf("seed not sent: %v", v.Seeds)
					}
					if b, ok := v.Create["backup_plan"]; !ok || b != nil {
						return fmt.Errorf("backup_plan must be an explicit null, got %v", b)
					}
					return nil
				}),
				func(s *terraform.State) error {
					if strings.Contains(s.String(), "s3cret") {
						return fmt.Errorf("the seed is in the state")
					}
					return nil
				}),
		},
		// A seed that changes without its version is not sent, and nothing else moves.
		resource.TestStep{Config: image(file) + strings.Replace(node, "s3cret", "other", 1), PlanOnly: true},
		// Another image replaces the VM.
		resource.TestStep{Config: image(imageFile(t, "two")) + node, ConfigPlanChecks: action(plancheck.ResourceActionReplace)},
	)
}

func TestImageFileMayGo(t *testing.T) {
	setup(t)
	file := imageFile(t, "one")
	run(t,
		resource.TestStep{Config: image(file)},
		resource.TestStep{PreConfig: func() { os.Remove(file) }, Config: image(file), PlanOnly: true},
		resource.TestStep{ResourceName: "fleetspace_image.os", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"source"}},
	)
}

func TestImageUploadFails(t *testing.T) {
	api := setup(t)
	api.FailNext = "image.store"
	file := imageFile(t, "one")
	run(t,
		resource.TestStep{Config: image(file), ExpectError: regexp.MustCompile("platform_error")},
		resource.TestStep{Config: image(file)}, // the half-made one is replaced
	)
}

func TestUpdateInPlace(t *testing.T) {
	api := setup(t)
	run(t,
		resource.TestStep{Config: vm(`  nics = { main = { mac = "BC:24:11:00:00:10" } }`)},
		resource.TestStep{
			Config: vm(`
  name        = "demo-b"
  description = "worker"
  backup_plan = "every-2h"
  on_boot     = true
  protected   = true
  balloon_mib = 1024
  boot_disk   = { size_gib = 30 }
  data_disks  = { data = { size_gib = 10 } }
  nics        = { main = { mac = "BC:24:11:00:00:10", network = "other", rate_mbps = 50 }, two = {} }`),
			ConfigPlanChecks: action(plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(has("data_disks.data.id", "scsi1"), has("nics.two.id", "net1"), has("nics.main.network", "other"),
				check(api, func(v *fakeapi.VM) error {
					if v.Doc["power"] != "running" || v.Doc["protected"] != true || v.Doc["disk_gib"] != 40 {
						return fmt.Errorf("unexpected VM: %v", v.Doc)
					}
					return nil
				})),
		},
		resource.TestStep{Config: vm(`
  name        = "demo-b"
  description = "worker"
  backup_plan = "every-2h"
  on_boot     = true
  protected   = true
  balloon_mib = 1024
  boot_disk   = { size_gib = 30 }
  data_disks  = { data = { size_gib = 10 } }
  nics        = { main = { mac = "BC:24:11:00:00:10", network = "other", rate_mbps = 50 }, two = {} }`), Destroy: true, ExpectError: regexp.MustCompile("protected = false")},
		// Null clears, and a card whose model changes is replaced with the same address.
		resource.TestStep{
			Config: vm(`
  name       = "demo-b"
  boot_disk  = { size_gib = 30 }
  data_disks = { data = { size_gib = 10 } }
  nics       = { main = { mac = "BC:24:11:00:00:10", model = "e1000" } }`),
			Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckNoResourceAttr(addr, "balloon_mib"), has("nics.main.mac", "BC:24:11:00:00:10"), has("nics.main.model", "e1000"), has("nics.%", "1")),
		},
	)
}

func TestChangesThatNeedAStop(t *testing.T) {
	api := setup(t)
	first := vm("  data_disks = { data = { size_gib = 10 } }\n  cloud_init = { user_data = \"one\" }")
	second := "  cloud_init = { user_data = \"two\", version = 2 }\n  memory_mib = 6144\n"
	run(t,
		resource.TestStep{Config: first},
		resource.TestStep{Config: vm(second), ExpectError: regexp.MustCompile("needs the VM stopped")},
		resource.TestStep{
			Config: vm(second + "  allow_stopping_for_update = true"),
			Check: resource.ComposeAggregateTestCheckFunc(has("restart_required", "false"), has("started", "true"),
				check(api, func(v *fakeapi.VM) error {
					stops := 0
					for _, c := range api.Calls {
						if strings.HasSuffix(c, "/power") {
							stops++
						}
					}
					if stops != 2 || v.Doc["power"] != "running" || len(v.Seeds) != 2 || v.Seeds[1]["user_data"] != "two" || len(v.Doc["disks"].([]fakeapi.M)) != 1 {
						return fmt.Errorf("%d power actions, VM %v, seeds %v", stops, v.Doc, v.Seeds)
					}
					return nil
				})),
		},
		// Removing the seed once the system is installed.
		resource.TestStep{Config: vm("  memory_mib = 6144\n  started = false"), Check: check(api, func(v *fakeapi.VM) error {
			if v.Doc["cloud_init"] != false || v.Doc["power"] != "stopped" {
				return fmt.Errorf("unexpected VM: %v", v.Doc)
			}
			return nil
		})},
	)
}

func TestMemoryWaitsForRestart(t *testing.T) {
	setup(t)
	run(t, resource.TestStep{Config: vm("")},
		resource.TestStep{Config: vm("  memory_mib = 6144"), Check: has("restart_required", "true")})
}

func TestShutdownNeverForced(t *testing.T) {
	api := setup(t)
	prov := "provider \"fleetspace\" { shutdown_timeout = \"30ms\" }\n"
	run(t,
		resource.TestStep{Config: prov + vm("")},
		resource.TestStep{PreConfig: func() { api.With(func() { api.IgnoreShutdown = true }) },
			Config: prov + vm("  started = false"), ExpectError: regexp.MustCompile(`still\s+"running"`)},
		resource.TestStep{PreConfig: func() { api.With(func() { api.IgnoreShutdown = false }) }, Config: prov + vm("  started = false"), Check: has("started", "false")},
	)
}

func TestRefusedAtPlan(t *testing.T) {
	setup(t)
	bad := func(extra, want string) resource.TestStep {
		return resource.TestStep{Config: vm(extra), ExpectError: regexp.MustCompile(want)}
	}
	run(t,
		bad("  secure_boot = true\n  firmware = \"bios\"", "needs UEFI"),
		bad("  boot_disk = {}", "Missing size"),
		bad("  balloon_mib = 9000", "above memory_mib"),
		bad("  nics = { a = { mac = \"01:00:00:00:00:00\" } }", "unicast"),
		resource.TestStep{Config: vm("  data_disks = { data = { size_gib = 10 } }")},
		bad("  boot_disk = { size_gib = 10 }\n  data_disks = { data = { size_gib = 10 } }", "only grows"),
		bad("  data_disks = { data = { size_gib = 10, bus = \"virtio\" } }", "cannot change in place"),
	)
}

// A plan run without the VPN gets 404 everywhere. It must fail, never conclude that the VMs are gone.
func TestVPNDown(t *testing.T) {
	api := setup(t)
	run(t,
		resource.TestStep{Config: vm("")},
		resource.TestStep{PreConfig: func() { api.With(func() { api.OutsideVPN = true }) }, Config: vm(""), PlanOnly: true, ExpectError: regexp.MustCompile("check\\s+the\\s+VPN")},
		resource.TestStep{PreConfig: func() { api.With(func() { api.OutsideVPN = false }) }, Config: vm(""), PlanOnly: true},
	)
}

func TestDeletedOutside(t *testing.T) {
	api := setup(t)
	run(t,
		resource.TestStep{Config: vm("")},
		resource.TestStep{PreConfig: func() { api.With(func() { clear(api.VMs) }) }, Config: vm(""), ConfigPlanChecks: action(plancheck.ResourceActionCreate)},
	)
}

func TestLostAnswerMakesOneVM(t *testing.T) {
	api := setup(t)
	api.DropOnce, api.BusyTimes = true, 2
	run(t, resource.TestStep{Config: vm(""), Check: check(api, func(*fakeapi.VM) error {
		if len(api.VMs) != 1 {
			return fmt.Errorf("%d VMs", len(api.VMs))
		}
		return nil
	})})
}

func TestCreationFails(t *testing.T) {
	api := setup(t)
	api.FailNext = "vm.create"
	run(t, resource.TestStep{Config: vm(""), ExpectError: regexp.MustCompile("no_capacity")}, resource.TestStep{Config: vm("")})
}

// A failure half-way keeps what was done: the next apply neither redoes nor destroys it.
func TestUpdateFailsHalfWay(t *testing.T) {
	api := setup(t)
	next := vm("  data_disks = { data = { size_gib = 10 } }\n  nics = { main = {}, two = {} }")
	run(t,
		resource.TestStep{Config: vm("")},
		resource.TestStep{PreConfig: func() { api.With(func() { api.FailNext = "nic.add" }) }, Config: next, ExpectError: regexp.MustCompile("platform_error")},
		resource.TestStep{Config: next, Check: resource.ComposeAggregateTestCheckFunc(has("data_disks.data.id", "scsi1"), check(api, func(v *fakeapi.VM) error {
			if n := len(v.Doc["disks"].([]fakeapi.M)); n != 2 {
				return fmt.Errorf("%d disks", n)
			}
			return nil
		}))},
	)
}

func TestImport(t *testing.T) {
	api := setup(t)
	cfg := vm("  firmware = \"uefi\"\n  watchdog = \"reset\"\n  cloud_init = { user_data = \"x\" }\n  data_disks = { scsi1 = { size_gib = 10, ssd = true } }\n  nics = { net0 = {} }")
	forget := "removed {\n  from = fleetspace_vm.a\n  lifecycle { destroy = false }\n}\n"
	id := ""
	run(t,
		resource.TestStep{Config: cfg, Check: check(api, func(v *fakeapi.VM) error { id = v.Doc["id"].(string); return nil })},
		resource.TestStep{Config: forget},
		resource.TestStep{
			// The options the API does not tell are taken from the configuration: the VM is neither replaced nor stopped.
			ConfigFile: func(config.TestStepConfigRequest) string {
				f := filepath.Join(t.TempDir(), "main.tf")
				_ = os.WriteFile(f, []byte(cfg+"import {\n  to = fleetspace_vm.a\n  id = \""+id+"\"\n}\n"), 0o600)
				return f
			},
			ConfigPlanChecks: action(plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(has("firmware", "uefi"), has("data_disks.scsi1.ssd", "true"), check(api, func(v *fakeapi.VM) error {
				if v.Doc["id"] != id || len(v.Seeds) != 1 {
					return fmt.Errorf("the VM changed: %v", v.Doc)
				}
				return nil
			})),
		},
		resource.TestStep{Config: cfg, PlanOnly: true},
	)
}

func TestQuota(t *testing.T) {
	setup(t)
	run(t, resource.TestStep{Config: vm("  cpu = { cores = 20 }"), ExpectError: regexp.MustCompile(`vcpus:\s+used\s+0,\s+limit\s+16,\s+requested\s+20`)})
}
