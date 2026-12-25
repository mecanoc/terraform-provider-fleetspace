# Releasing

A version is a `v*` tag on `main`. The `release` workflow runs the tests again, builds the binaries, signs their checksums and publishes a GitHub release. The Terraform Registry picks it up by itself.

## Publish a version

```bash
git switch main && git pull
git tag v0.1.0
git push origin v0.1.0
```

Only an admin can create such a tag, and nobody can move or delete it. A bad version is fixed by a new one: `terraform init` refuses a version whose content changed.

Before tagging, try the build on a real space with a throwaway VM: the tests only know the fake API.

While the version is below 1.0, a change that breaks a configuration raises the second number (`0.1` to `0.2`).

## Set up, once

### 1. The repository settings

After the first push of `main`:

```bash
bash scripts/github-setup.sh
```

It needs `gh`, connected to an admin account, and `jq`.

### 2. The signing key

The Registry accepts RSA and DSA keys, not the elliptic ones GnuPG proposes by default.

```bash
gpg --quick-generate-key "Mecanoc Terraform <EMAIL>" rsa4096 sign never
gpg --armor --export-secret-keys "Mecanoc Terraform" \
  | gh secret set GPG_PRIVATE_KEY --repo mecanoc/terraform-provider-fleetspace --env release
gh secret set GPG_PASSPHRASE --repo mecanoc/terraform-provider-fleetspace --env release
gpg --armor --export "Mecanoc Terraform"     # the public key, for the next step
```

Give the key a passphrase, and keep a copy of both outside this computer: without them, no more version under this key.

### 3. The Terraform Registry

After the first release is published on GitHub:

1. Sign in on [registry.terraform.io](https://registry.terraform.io) with a GitHub account that is admin of the organisation.
2. In the settings of the namespace, add the public key.
3. Publish > Provider, then choose this repository.
