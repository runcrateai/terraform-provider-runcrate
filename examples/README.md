# Examples

- `provider/provider.tf`: the provider block, shown on the provider page of the docs.
- `resources/<name>/resource.tf` and `import.sh`: shown on each resource's page.
- `data-sources/<name>/data-source.tf`: shown on each data source's page.
- `full/main.tf`: a GPU machine with an SSH key, a firewall rule and an HTTPS link. Run it with
  `RUNCRATE_API_KEY` set: `terraform init && terraform apply`.

`make generate` formats these files and renders `docs/` from them.
