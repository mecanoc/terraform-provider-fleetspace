resource "fleetspace_image" "debian" {
  name   = "debian-13"
  format = "qcow2"
  source = "${path.module}/debian-13.qcow2"
}
