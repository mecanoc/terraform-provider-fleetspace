terraform {
  required_providers {
    fleetspace = {
      source  = "mecanoc/fleetspace"
      version = "~> 0.1"
    }
  }
}

# The token comes from the FLEETSPACE_TOKEN environment variable.
provider "fleetspace" {
  endpoint = "https://fleet.example.com/api/v1/spaces"
  space    = "demo"
}
