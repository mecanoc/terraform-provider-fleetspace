# Terraform provider for Proxmox Fleet spaces

Manages the virtual machines and the images of a space of Proxmox Fleet (API `/api/v1/spaces`, contract 0.9.0).

| Type | Name | Role |
|---|---|---|
| Resource | `fleetspace_image` | Sends a local `qcow2`, `raw` or `iso` file |
| Resource | `fleetspace_vm` | A VM: disks, network cards, CD-ROM, cloud-init, power |
| Data source | `fleetspace_space` | Networks, storages, backup plans, quotas |

Read [the documentation](docs/index.md) before using it: some changes replace a VM, or need it stopped.

## Use

```hcl
terraform {
  required_providers {
    fleetspace = {
      source  = "mecanoc/fleetspace"
      version = "~> 0.1"
    }
  }
}
```

`terraform init` downloads the provider from the Terraform Registry, once a version is published there.

To use a version built here instead:

```bash
VERSION=0.1.0
DEST=~/.terraform.d/plugins/registry.terraform.io/mecanoc/fleetspace/$VERSION/$(go env GOOS)_$(go env GOARCH)
mkdir -p "$DEST"
go build -trimpath -ldflags "-s -w -X main.version=$VERSION" \
  -o "$DEST/terraform-provider-fleetspace_v$VERSION" .
```

Remove that directory to go back to the Registry: while it exists, Terraform looks nowhere else.

## Develop

```bash
gofmt -l . && go vet ./...
TF_ACC=1 go test ./...        # needs terraform in the PATH, makes no real VM
go generate ./...             # after a change of the schema or of the examples
```

The tests drive the real Terraform against a fake API held in memory (`internal/fakeapi`), and compare every request and every answer with the contract in `internal/fakeapi/openapi.json`. When the API changes, replace that file, run the tests, then adapt `internal/client/types.go`.

Releases: see [RELEASING.md](RELEASING.md). Security: see [SECURITY.md](SECURITY.md). Licence: [MPL 2.0](LICENSE).
