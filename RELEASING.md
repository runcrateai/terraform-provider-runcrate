# Releasing

How to publish a version of `terraform-provider-runcrate` to the Terraform Registry and the OpenTofu Registry.
The build and the signature are made locally with GoReleaser; GitHub only hosts the release assets, which both
registries read. GoReleaser never gets a GitHub token: it builds with `--skip=publish` and `gh` uploads.

## What you need

- `go`, `goreleaser` (v2), `gpg`, `gh` signed in as an owner of the `runcrateai` organization.
- The signing key, in the macOS login keychain:
  - `runcrate-terraform-gpg-private`: the armored private key, base64.
  - `runcrate-terraform-gpg-passphrase`: its passphrase.
- The public key is in the repo at `.release/public-key.asc`:
  `Runcrate Terraform Provider <hello@runcrate.ai>`, RSA 4096, no expiry,
  fingerprint `1F9512ED5E64A3E72FDBEACA4B820DD265C862F3`.

## First release (v0.1.0)

### 1. Create the public repository and push

The registries require a public GitHub repository named `terraform-provider-<name>`.

```shell
cd ~/Documents/GitHub/terraform-provider-runcrate
gh repo create runcrateai/terraform-provider-runcrate --public \
  --description "Terraform and OpenTofu provider for Runcrate GPU cloud" \
  --homepage "https://www.runcrate.ai/?utm_source=terraform&utm_medium=directory&utm_campaign=gpu_pricing" \
  --source . --remote origin
git push -u origin main
gh repo edit runcrateai/terraform-provider-runcrate --add-topic terraform-provider,opentofu-provider,terraform,opentofu,gpu,runcrate
```

### 2. Check, then tag

```shell
make test && make lint
make generate && git diff --exit-code docs/   # docs are current
git tag -a v0.1.0 -m "v0.1.0"
git push origin v0.1.0
```

### 3. Build and sign

The key goes into a throwaway GnuPG home, so nothing stays on disk after the build.

```shell
export GNUPGHOME="$(mktemp -d)"; chmod 700 "$GNUPGHOME"
export GPG_PASSPHRASE="$(security find-generic-password -s runcrate-terraform-gpg-passphrase -w)"
security find-generic-password -s runcrate-terraform-gpg-private -w | base64 -d \
  | gpg --batch --pinentry-mode loopback --passphrase "$GPG_PASSPHRASE" --import
export GPG_FINGERPRINT=1F9512ED5E64A3E72FDBEACA4B820DD265C862F3
unset GITHUB_TOKEN GH_TOKEN

goreleaser release --clean --skip=publish

# The manifest is a release asset too; GoReleaser only adds it when it publishes.
cp terraform-registry-manifest.json dist/terraform-provider-runcrate_0.1.0_manifest.json

# Check the signature and the sums before uploading.
(cd dist && gpg --batch --verify terraform-provider-runcrate_0.1.0_SHA256SUMS.sig terraform-provider-runcrate_0.1.0_SHA256SUMS \
  && shasum -a 256 -c terraform-provider-runcrate_0.1.0_SHA256SUMS)

gpgconf --kill gpg-agent; rm -rf "$GNUPGHOME"; unset GNUPGHOME GPG_PASSPHRASE
```

`dist/` then holds these 9 release assets:

```
terraform-provider-runcrate_0.1.0_darwin_amd64.zip
terraform-provider-runcrate_0.1.0_darwin_arm64.zip
terraform-provider-runcrate_0.1.0_linux_amd64.zip
terraform-provider-runcrate_0.1.0_linux_arm64.zip
terraform-provider-runcrate_0.1.0_windows_amd64.zip
terraform-provider-runcrate_0.1.0_windows_arm64.zip
terraform-provider-runcrate_0.1.0_manifest.json
terraform-provider-runcrate_0.1.0_SHA256SUMS
terraform-provider-runcrate_0.1.0_SHA256SUMS.sig
```

### 4. Create the GitHub release

Upload exactly those files (not `dist/artifacts.json`, `dist/metadata.json`, `dist/config.yaml` or the build folders):

```shell
cd dist
gh release create v0.1.0 --repo runcrateai/terraform-provider-runcrate \
  --title "v0.1.0" --notes-file ../CHANGELOG.md \
  terraform-provider-runcrate_0.1.0_darwin_amd64.zip \
  terraform-provider-runcrate_0.1.0_darwin_arm64.zip \
  terraform-provider-runcrate_0.1.0_linux_amd64.zip \
  terraform-provider-runcrate_0.1.0_linux_arm64.zip \
  terraform-provider-runcrate_0.1.0_windows_amd64.zip \
  terraform-provider-runcrate_0.1.0_windows_arm64.zip \
  terraform-provider-runcrate_0.1.0_manifest.json \
  terraform-provider-runcrate_0.1.0_SHA256SUMS \
  terraform-provider-runcrate_0.1.0_SHA256SUMS.sig
cd ..
```

### 5. Publish on the Terraform Registry

1. Sign in at <https://registry.terraform.io> with GitHub, as an owner of `runcrateai`, and allow the registry to read
   the organization.
2. User settings, **Signing Keys**: add the contents of `.release/public-key.asc` for the `runcrateai` namespace.
3. **Publish**, **Provider**: pick `runcrateai/terraform-provider-runcrate`, category "Infrastructure"
   (or "Cloud Automation"), and publish. The registry reads v0.1.0 from the GitHub release and installs a webhook, so
   later tags publish on their own once their release assets are up.
4. Check: <https://registry.terraform.io/providers/runcrateai/runcrate/latest>, then `terraform init` the README
   quick start in an empty directory.

### 6. Publish on the OpenTofu Registry

Open a "Submit new Provider" issue at <https://github.com/opentofu/registry/issues/new/choose> with the repository
`runcrateai/terraform-provider-runcrate`, then a "Submit new Provider Signing Key" issue for the `runcrateai`
namespace with the contents of `.release/public-key.asc`. Once both are merged the registry picks up the GitHub
releases on its own. Check <https://search.opentofu.org/provider/runcrateai/runcrate> and `tofu init`.

## Later releases

1. Add the version to `CHANGELOG.md`, commit.
2. Steps 2 to 4 with the new version (`v0.2.0` and `0.2.0` in the file names).
3. The Terraform Registry publishes from the webhook; the OpenTofu Registry polls. Nothing else to do.

## If the key is ever lost or leaked

Generate a new key the same way (RSA 4096, `Runcrate Terraform Provider <hello@runcrate.ai>`), replace both keychain
items and `.release/public-key.asc`, add the new public key in both registries, and remove the old one from them.
Versions already published stay valid under the key they were signed with.
