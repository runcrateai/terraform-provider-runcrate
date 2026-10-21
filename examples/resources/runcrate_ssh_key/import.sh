# An SSH key is imported by its ID. The API never returns the public key,
# so the configured public_key is taken as is after the import.
terraform import runcrate_ssh_key.laptop 3f0c1a52-8d7e-4b0a-9a51-2d1f6c7e9b10
