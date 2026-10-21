## 0.1.0 (Unreleased)

FEATURES:

* **New resource:** `runcrate_instance`: launch a machine by GPU type or by an option from `runcrate_instance_types`, wait until it runs, change its auto stop in place.
* **New resource:** `runcrate_instance_link`: an HTTPS link to a port of a machine, for the workspace, the public or a list of addresses.
* **New resource:** `runcrate_ssh_key`
* **New resource:** `runcrate_firewall_rule`: a port or range opened on the machines of the API key's environment.
* **New resource:** `runcrate_volume`: a storage volume that grows in place.
* **New resource:** `runcrate_schedule`: start a machine or a job once or on a cron.
* **New data source:** `runcrate_instance_types`: launchable options with their live price per hour.
* **New data source:** `runcrate_templates`
* **New data source:** `runcrate_storage_regions`
* **New data source:** `runcrate_environment`: the API key's environment, with its budget and spend.
* **New data source:** `runcrate_secrets`: the names of the environment's secrets.
