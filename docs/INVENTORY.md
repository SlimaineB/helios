# Inventory and SSH execution

> **Status: implemented.** When an application has an inventory, the assigned
> agent runs the playbook against it over SSH and nothing is installed on the
> managed hosts. Without an inventory the same agent runs the playbook locally.

This page covers how the agent obtains an inventory and how the hub-managed
inventory editor works.

## Inventory sources

An application chooses where its inventory comes from:

| `inventory_source` | Meaning |
|--------------------|---------|
| `repo` (default) | Read `inventory_path` from the application repository at run time. Empty means local execution. An optional Helios override can replace the parsed groups. |
| `hub` | Use the inventory edited in Helios (stored in the hub database). |

An application with `inventory_source=repo` and an empty `inventory_path`, or
with no inventory configured at all, runs locally on the assigned agent.

### Repository inventory

The inventory is versioned in the application's Git repository together with
the playbook, `group_vars` and `host_vars`.

| Field | Meaning |
|-------|---------|
| `inventory_path` | Path (file, directory, executable script or plugin config) inside the repo, relative to the repo root. |

`inventory_path` may point at a single file (`inventory/hosts.ini`,
`inventory/hosts.yml`) or a directory of inventory sources, as Ansible supports.

#### Dynamic inventory

Ansible dynamic inventories are supported through the same `inventory_path`
field. Point it at either:

- an **executable dynamic inventory script** (first line `#!`, mode `0755`) that
  prints inventory JSON; or
- an **inventory plugin configuration** (a YAML file whose top-level key is
  `plugin:`, e.g. `amazon.aws.aws_ec2`).

The agent passes the path straight to `ansible-playbook -i`, so Ansible
executes the script or loads the plugin at run time. Dynamic inventories are
resolved on the agent, not by the hub: the application page shows a "Dynamic
inventory" note instead of a host preview, because running arbitrary inventory
code (or contacting a cloud provider) on the hub would be unsafe and may need
credentials that only the agent has.

Requirements:

- scripts must be committed with the executable bit set (`git update-index
  --chmod=+x`), otherwise the run fails with an explicit error;
- plugin collections/requirements must already be installed on the agent;
- credentials used by the script or plugin come from the agent environment,
  `group_vars`/`host_vars`, or the plugin's own configuration, not from Helios.

```yaml
# inventory/aws_ec2.yml
plugin: amazon.aws.aws_ec2
regions:
  - eu-west-1
filters:
  tag:Role: web
```

A directory may mix static files and dynamic sources; Ansible merges them.

#### Repository overrides

The Inventory editor on the application page works for `repo` sources too.
Editing a preview and saving stores the effective groups as a Helios override
in `inventory_data`; the application keeps `inventory_source=repo` and the
repository file remains the baseline. The page shows a **Not synced with repo**
badge while the override differs from the parsed repository inventory, and
**Reset to repo** deletes the override.

At checkin Helios presents an overridden repo inventory to the agent as
hub-managed data, so the agent uses the override verbatim instead of reading the
repository file. Redacted values are restored from the stored override (or from
the parsed repository inventory on the first save) before persisting.

### Helios-managed inventory

With `inventory_source=hub`, operators edit groups, hosts and variables directly
in the application page. Helios stores the inventory as a JSON document on the
application row (`inventory_data`), so it can change without a Git commit.

The editor supports:

- groups, nested groups (`children`), and group variables;
- hosts with arbitrary Ansible connection variables (`ansible_host`,
  `ansible_user`, `ansible_port`, `ansible_ssh_common_args`, ...);
- adding/removing groups and hosts inline, with validation before saving.

At checkin the hub sends the document to the assigned agent. The agent renders
it to a private temporary INI file (`0600`), passes `-i <file>` to Ansible, and
removes the file after the run. Hub-managed inventory data is only sent to
assigned agents, never exposed through the general application API.

The API is `GET`/`PUT /api/v1/applications/{appId}/inventory`, plus
`DELETE /api/v1/applications/{appId}/inventory` to clear a hub inventory or drop
a repo override. `PUT` accepts `{"groups":[...]}` in the same canonical shape
returned by `GET`; it works for both sources and keeps `inventory_source`
unchanged. For repo inventories the response includes `"overridden": true` when
the saved groups differ from the repository baseline. Values shown as `••••••`
are restored from the stored override or the parsed repository inventory on
save, so editing a preview does not overwrite a secret with the placeholder.

## Previewing the inventory in the UI

The application page has an **Inventory** panel. For `repo`, the hub reads the
static inventory from its repo snapshot cache and lists groups, children and
hosts. For both sources the panel is an editor when the operator has update
permission; saving a repo source creates an override. Values for
password/secret/token variables are redacted in both modes.

Warnings explain an empty `inventory_path`, a disabled snapshot cache, unreadable
files or parse errors.

## Invocation

The assigned agent runs the playbook against the inventory as a whole:

```sh
ansible-playbook \
  -i <repo>/<inventory_path or rendered hub inventory> \
  --connection ssh \
  --private-key <agent SSH key> \
  [--limit <selected hosts>] \
  --check --diff \
  -e '<merged vars>' \
  <playbook>
```

The **Apply** and **Check** buttons open a host picker when the inventory
exposes hosts. Selected hosts are sent as `hosts` on
`POST /api/v1/applications/{appId}/run`, stored on the queued command, and passed
to Ansible as `--limit`. With a dynamic inventory the hub cannot preview hosts,
so the run targets the inventory as-is.

When several agents are assigned to the same application, each one runs the
playbook against the shared inventory and produces its own `runs` row.

## SSH credentials

SSH credentials belong to the **inventory**, not to the hub:

- set `ansible_user` / `ansible_ssh_private_key_file` (or
  `ansible_ssh_common_args`) in the inventory, `group_vars` or `host_vars`;
- or mount a key on the controller agent and pass it with `--ssh-key`.

Hub inventories may contain passwords or key paths as Ansible variables; they
are sent only to the assigned agents. Treat a controller agent as trusted
infrastructure because it receives application variables and inventory data.

```ini
# inventory/hosts.ini
[web]
web-1 ansible_host=10.0.0.11 ansible_user=deploy
web-2 ansible_host=10.0.0.12 ansible_user=deploy

[web:vars]
ansible_ssh_common_args=-o ProxyJump=bastion.example.com
```

## Validation

- A missing or unreadable `inventory_path` fails the run with an explicit error.
- A hub inventory with no groups or hosts is allowed to save, but the run will
  fail if Ansible cannot match any host.
- Ansible parse errors are returned in the run result and stored on the run.

## Variables precedence

Helios variables are passed as extra vars (`-e`), which have the **highest**
Ansible precedence. They therefore override inventory `group_vars` /
`host_vars`. Application variables win over the repo's inventory vars. This is
documented so teams do not expect the reverse.

## Scope

- **Two sources**: repository files/directories (including dynamic inventory
  scripts and plugin configs) or a hub-managed inventory document edited in
  Helios.
- External dynamic inventory sources are executed by the agent; cloud provider
  data is not synced into the hub inventory. Use a dynamic script/plugin when
  the inventory must be generated at run time.
- One inventory per application.
- With an inventory the connection is SSH; without one the agent runs locally.

## Example

Application:

```yaml
apiVersion: helios.dev/v1alpha1
kind: Application
metadata:
  name: web
  project: prod
spec:
  repoURL: https://github.com/acme/web-infra.git
  branch: main
  path: ansible/site.yml
  inventoryPath: inventory/hosts.ini
```

Assign the application to the controller agent in **Applications → Assigned
agents**. See [Optional GitOps](GITOPS.md) for the manifest reference.
