resource "fleetspace_vm" "web" {
  name        = "demo-web-1"
  backup_plan = "daily"
  cpu         = { cores = 2 }
  memory_mib  = 2048

  boot_disk  = { image = fleetspace_image.debian.id, size_gib = 20 }
  data_disks = { data = { size_gib = 50 } }
  nics       = { main = {} }

  cloud_init = {
    user_data = <<-EOT
      #cloud-config
      ssh_authorized_keys:
        - ssh-ed25519 AAAA...
    EOT
  }
}
