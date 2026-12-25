data "fleetspace_space" "this" {}

output "memory_left_mib" {
  value = data.fleetspace_space.this.usage.memory_mib.limit - data.fleetspace_space.this.usage.memory_mib.used
}
