# One Talos control plane and three workers.
#
#   export FLEETSPACE_TOKEN=...
#   terraform init && terraform apply

terraform {
  required_version = ">= 1.11" # write-only attributes
  required_providers {
    fleetspace = {
      source  = "mecanoc/fleetspace"
      version = "~> 0.1"
    }
    talos = {
      source  = "siderolabs/talos"
      version = "0.12.0"
    }
  }
}

provider "fleetspace" {
  endpoint = "https://fleet.example.com/api/v1/spaces"
  space    = "demo"
}

variable "talos_image" {
  description = "Path of nocloud-amd64.qcow2, taken from factory.talos.dev"
  type        = string
  default     = "nocloud-amd64.qcow2"
}

locals {
  talos_version = "v1.15.0"
  # Talos without extensions. Change it together with the image.
  schematic = "376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba"
  endpoint  = "https://192.0.2.11:6443"

  nodes = {
    cp-1 = { ip = "192.0.2.11", type = "controlplane", memory = 4096, disk = 20 }
    w-1  = { ip = "192.0.2.21", type = "worker", memory = 8192, disk = 40 }
    w-2  = { ip = "192.0.2.22", type = "worker", memory = 8192, disk = 40 }
    w-3  = { ip = "192.0.2.23", type = "worker", memory = 8192, disk = 40 }
  }
  # Talos does not match a card by a name such as e*: the address is chosen here.
  macs = { for k, n in local.nodes : k => format("bc:24:11:00:00:%02x", tonumber(split(".", n.ip)[3])) }
}

data "fleetspace_space" "this" {}

resource "fleetspace_image" "talos" {
  name   = "talos-${local.talos_version}-nocloud"
  format = "qcow2"
  source = var.talos_image
}

resource "talos_machine_secrets" "this" {
  talos_version = local.talos_version
}

data "talos_machine_configuration" "node" {
  for_each         = local.nodes
  cluster_name     = "demo"
  cluster_endpoint = local.endpoint
  machine_type     = each.value.type
  machine_secrets  = talos_machine_secrets.this.machine_secrets
  talos_version    = local.talos_version
  config_patches = [yamlencode({
    machine = { install = {
      disk  = "/dev/sda"
      image = "factory.talos.dev/nocloud-installer/${local.schematic}:${local.talos_version}"
    } }
  })]
}

resource "fleetspace_vm" "node" {
  for_each = local.nodes

  name        = "${data.fleetspace_space.this.name_prefix}${each.key}"
  backup_plan = "none"
  cpu         = { cores = 2 }
  memory_mib  = each.value.memory
  boot_disk   = { image = fleetspace_image.talos.id, size_gib = each.value.disk }
  nics        = { main = { mac = local.macs[each.key] } }

  guest_agent = false # not in this Talos image
  on_boot     = true

  cloud_init = {
    user_data = data.talos_machine_configuration.node[each.key].machine_configuration
    network_config = yamlencode({
      version = 2
      ethernets = { id0 = {
        match       = { macaddress = local.macs[each.key] }
        addresses   = ["${each.value.ip}/24"]
        routes      = [{ to = "default", via = "192.0.2.1" }]
        nameservers = { addresses = ["1.1.1.1"] }
      } }
    })
  }

  lifecycle {
    # A new image is for the next VMs. Without this line it would replace every
    # node: Talos is upgraded with talosctl upgrade.
    ignore_changes = [boot_disk.image]
  }
}

output "quotas" {
  value = data.fleetspace_space.this.usage
}
