# Helios

Helios keeps your Linux servers configured from Git. You define the desired
state in an Ansible playbook; Helios checks every managed server for drift and
can re-apply the playbook automatically.

**You do not need Go, Node, Docker or build tools to install Helios.** The
installer downloads a release package and sets up a systemd service.

## Install in 5 minutes

**Requirements:** a Linux server (amd64 or arm64) with systemd, root access to run the installer, and port `8080` reachable from your browser.

### 1. Install the hub

```sh
curl -fsSL https://github.com/SlimaineB/helios/releases/latest/download/install.sh \
  | sudo sh -s -- server \
      --base-url http://YOUR_SERVER_IP:8080 \
      --operator-password 'REPLACE_WITH_LONG_RANDOM_PASSWORD'
```

Open **http://YOUR_SERVER_IP:8080** and sign in as `admin` with the password you
chose. Data is stored in `/var/lib/helios/helios.db`.

```sh
systemctl status helios-server
curl -fsS http://127.0.0.1:8080/api/v1/health
```

If the browser cannot connect, allow TCP `8080` in your firewall or cloud
security group.

### 2. Install an agent on each managed server

In the UI, open **Instances → Register instance**, copy the token shown once,
then run this **on the server you want Helios to manage**:

```sh
curl -fsSL https://github.com/SlimaineB/helios/releases/latest/download/install.sh \
  | sudo sh -s -- agent \
      --server http://YOUR_SERVER_IP:8080 \
      --token 'PASTE_INSTANCE_TOKEN' \
      --poll-interval 30s
```

The agent installs `git`, `ansible-core` and `ansible.posix`, starts
`helios-agent.service`, and appears in the UI within about 30 seconds.

The agent does **not** require root. The system-wide installer uses root for OS
packages and the systemd unit; you can instead run the same binary as a normal
user with a user-level service (see
[Rootless install](docs/INSTALL.md#rootless-install-no-root)). Either way the
agent process and its playbooks run unprivileged by default. If a playbook must
create system users, install packages, or write outside the agent state
dir/home, opt that host into root with a systemd override:
`systemctl edit helios-agent` and set `User=root`/`Group=root`.

### Remote servers without installing an agent: runners

For hosts that must stay agentless, run a **`helios-runner`** on a
controller/bastion and mark the application as **runner mode**. Nothing is
installed on the managed hosts and Ansible runs over SSH:

```text
hub  ──HTTPS heartbeat/claim/result──▶  helios-runner  ──ssh──▶  inventory hosts
```

- The **managed hosts** need `sshd`, `python3` and an SSH account the runner can
  log into. They do not need the agent or `ansible-core`.
- The **runner** needs `git`, `ansible-core`, `ansible.posix` and the SSH
  identity used by the inventories. It advertises tags (for example
  `--tags eu,web`), claims matching jobs and reports the result.
- The **hub** needs `HELIOS_RUNNER_TOKEN`. Each runner-mode application declares
  `runner_tags` and an inventory source: a repo `inventory_path` (static file,
  directory, dynamic script or inventory plugin config) or a hub-managed
  inventory edited in Helios.

Runners are stateless workers: any runner with the required tags can take the
next queued job, and jobs are requeued if a runner disappears. Start one or more
processes per network segment; no leader election is required.

```sh
HELIOS_SERVER=https://hub.example.com \
HELIOS_RUNNER_TOKEN='...' \
HELIOS_RUNNER_TAGS=eu,web \
HELIOS_RUNNER_SSH_KEY=/etc/helios/runner_id \
helios-runner
```

See [Runners](docs/RUNNERS.md) and [Inventory](docs/INVENTORY.md) for the job
lifecycle, tags, capacity and security. Runner mode v1 does not auto-heal or
schedule drift checks; use the agent for those.

**Large fleet?** Enable the hub's [repo snapshot cache](docs/INSTALL.md#repo-snapshot-cache)
so agents download one immutable tarball per commit instead of cloning the same
repository on every host. It is size- and age-capped, and agents fall back to
git automatically if the cache is unavailable.

### 3. Add an application

In the UI, open **Applications → New application**. Enter the Git repository
that contains your Ansible playbook, the branch or tag, and the playbook path
(for example `site.yml`). For agent mode, assign it to instances and click
**Check** (or wait for the first sync). For runner mode, choose
`runner_tags` and an inventory source: the repository `inventory_path`, or
**Helios** to edit groups and hosts directly in the application page, then click
**Run** to queue a job.

### Something went wrong?

| Problem | Check |
|---------|-------|
| Browser cannot reach the UI | firewall/security group allows TCP 8080; `systemctl status helios-server` |
| Login fails | use the exact `--operator-password` from step 1 (user `admin`) |
| Agent not listed | `systemctl status helios-agent`; `journalctl -u helios-agent -f` |
| Agent listed but app not synced | check the repo URL/path and agent logs; the repo must be reachable from the managed server |

Other install methods:
[Docker](docs/INSTALL.md#option-a--single-host-docker-compose-recommended-for-a-first-install) ·
[Kubernetes/Helm](docs/INSTALL.md#option-c--kubernetes-helm) ·
[agent details](docs/INSTALL.md#install-an-agent).
Developer setup, source builds and the demo: [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md).

## How it works

```
┌─────────────── EC2 / host ───────────────┐      ┌─────────── central hub ───────────┐
│                                           │      │                                       │
│  helios-agent (Go)                    │      │  helios-server (Go + SQLite/Postgres)
│   ├─ poll → POST /agent/checkin  ────────┼─────▶│  ├─ instances / tokens / auth        │
│   ├─ git clone/fetch repo[rev]            │      │  ├─ applications, assignments      │
│   ├─ ansible-playbook --check  (drift)    │      │  ├─ runs history + drift state      │
│   ├─ autoheal/apply on demand ────────────┼─────▶│  └─ commands (Sync/Check)           │
│   └─ report run result ───────────────────┼─────▶│                                       │
│                                           │      │  React+Vite dashboard (served here)  │
└───────────────────────────────────────────┘      └───────────────────────────────────────┘
```

- **Drift = `ansible-playbook --check`**: the agent clones the app's repo, runs
  the playbook against `localhost` in check mode (JSON stdout callback) and any
  task that *would change* the host is drift.
- **Target revision (ArgoCD style)**: the app's `branch` field is actually a
  *revision* — a branch, a tag, a SHA, or a **semver range** like `>=1.2.0 <2.0.0`,
  `^1.0.0`, `~1.2`, `1.x` or `*`. Ranges are resolved at sync time to the highest
  matching release tag (`git ls-remote --tags`); pre-release tags are only
  eligible if the range mentions one (e.g. `>=1.2.0-rc.1`).
- **Auto-heal** (optional): when drift is detected the agent applies immediately,
  then re-checks to confirm convergence — like ArgoCD `selfHeal`.
- **Sync / Check commands**: an operator clicks a button in the UI; the server
  persists a command the agent claims on its next poll and executes.
- **Multi-app**: an instance can be bound to several applications, each with its
  own repo/branch/path/vars and drift state.

## Operations

### Per-app sync interval

Each application carries a `sync_interval` (seconds, editable in the UI, `0`
= inherit). The agent wakes at the shortest interval due across its apps, still
checks in on every pass, and skips a git sync/drift check until that app's
interval has elapsed. The smallest accepted non-zero value is 10s. Manual
Sync/Check commands always run immediately.

### Fail-closed safety

The agent only acts on assignments/commands from a successful checkin. Before
any **apply** (autoheal or a Sync command) it probes `/api/v1/health` (which
also pings the database) and **refuses to deploy if the control plane is
unreachable**. A server outage or network partition therefore cannot trigger
changes from stale state; work resumes on the next successful checkin.

### Ignore drift patterns

An application can list `ignore_paths` (newline/comma separated globs, UI field
on the application form). The agent filters the check result before reporting:
patterns are matched case-insensitively against changed **task names**, **hosts**
and **resource targets** (`*` matches any sequence, including `/`). If every
change is ignored, the run is reported as `ok` instead of `drift`, which also
prevents autoheal from firing on cosmetic tasks. Checks are still recorded.

### Rollback (pinned revisions)

Every run carries the commit it ran. In the instance run history, **Rollback**
sets a per-assignment `target_revision` to that commit and queues an apply; the
agent simply sees a different `branch` at checkin, so no agent upgrade is
needed. While pinned, the UI shows a `pinned @sha` badge and a **Track branch**
button that clears the pin. Autoheal keeps applying the pinned revision, not the
branch tip. Rollback is blocked by sync windows like any other apply.

### Sync windows

`Sync windows` (UI page, `/api/v1/sync-windows`) freeze syncs per application or
globally:

- **deny** — freeze while the window is active;
- **allow** — freeze outside the window whenever at least one allow window
  exists for that scope.

Windows have an IANA timezone, weekday mask and start/end time (`start == end`
means all day; overnight windows such as 23:00→02:00 work). While frozen:
checks and drift reporting keep running, autoheal is turned off in the checkin
response, and manual Sync/Rollback return `409` (events still record the
attempt). This is the ArgoCD maintenance-window analogue, evaluated server-side.

For prod incidents there is also an **emergency global sync lock**
(`Sync windows` page, `/api/v1/sync-lock`): one toggle with a mandatory reason
freezes every apply/sync immediately, fleet-wide, while checks keep running. A
red banner is shown on every page while it is active.

### Notifications, retention, live updates, metrics, audit

- **Webhook**: set `HELIOS_WEBHOOK_URL` (optionally `HELIOS_WEBHOOK_SECRET` for an
  HMAC-SHA256 `X-Helios-Signature: sha256=…` header and
  `HELIOS_WEBHOOK_TIMEOUT`). Events: `run_failed`, `assignment_stuck`, `apply_ok`,
  `command_failed`, `sync_blocked`. Delivery is async/best-effort. The
  **Settings** page shows the effective endpoint and can send a test event.
- **Retention**: a background job prunes old history without deleting pending
  commands. Defaults: runs 90 days, completed commands 30 days, audit 365 days,
  every 6 hours. Tune with `HELIOS_RETENTION_RUNS`,
  `HELIOS_RETENTION_COMMANDS`, `HELIOS_RETENTION_AUDIT` and
  `HELIOS_RETENTION_INTERVAL` (`0` disables a TTL). The Settings page shows the
  last pass and deleted counts.
- **Live updates**: `GET /api/v1/events` is a server-sent event stream; the UI
  refreshes Instances, Applications, Overview and World map on run/command
  events, with polling retained as a fallback.
- **Metrics**: `GET /metrics` exposes Prometheus text with
  `helios_runs_total{instance,app,mode,status}`,
  `helios_commands_total{status}`,
  `helios_agent_checkins_total{instance}`,
  `helios_sync_frozen_total{app}` and `helios_build_info`. No client
  library dependency.
- **Audit**: every mutating operator API call (POST/PUT/PATCH/DELETE) is stored
  in `audit_log` with user, method, path, HTTP status and remote IP, and exposed
  at `/api/v1/audit` (UI **Audit** page). The endpoint accepts `q`, `method`,
  `status` (`ok`, `error`, `4xx`, `5xx`), `user`, `from` and `to`
  (`YYYY-MM-DD`) filters and returns distinct method/user facets for the UI.

### Projects and project-scoped RBAC

Projects group applications and instances and can restrict the git repositories
their applications may use (`repo_patterns`, newline-separated globs; empty =
any). Applications and instances carry a `project` (empty = global/default), an
application can only be assigned to an instance in the same project, and its
`repo_url` must match the project's patterns. Renaming a project cascades to its
applications/instances. Regions are a separate operator-managed catalog used by
the instance region dropdown, world map and filters; renaming a region cascades
to instances already using it.

RBAC rules may scope an operation to a project through the rule object:

```yaml
policies:
  - "p, role:dev, applications, get, finance"
  - "p, role:dev, applications, update, finance"
  - "p, role:dev, instances, get, finance"
  - "p, role:dev, commands, create, finance"
```

A project-scoped rule never grants access to the global scope; `*` still means
every project. List endpoints filter by the caller's visible projects, and
detail/mutation handlers enforce the object scope (the web UI hides controls it
knows are unavailable, but the server is authoritative). Repositories, projects,
regions, sync windows, config repositories and the audit log are global-admin
surfaces.

### Optional GitOps

Helios can reconcile its own control-plane objects from one or more Git config
repositories. This is **opt-in**: with no config repository configured, the API
and UI behave exactly as before. Supported manifests are `Project`,
`Repository`, `Application` and `Assignment` (`apiVersion:
helios.dev/v1alpha1`). Instances still register through the normal agent token
flow and are referenced by ID in assignments.

```yaml
apiVersion: helios.dev/v1alpha1
kind: Application
metadata:
  name: web
  project: finance
spec:
  repoURL: https://github.com/acme/finance-infra.git
  branch: main
  path: ansible/site.yml
  autoHeal: true
  syncInterval: 300
```

Configure a config repository from the **GitOps** page or
`/api/v1/config-repos`; the hub polls it every `poll_interval` seconds
(default 300, minimum 10) and a manual **Sync now** is always available.
Credentials come from the existing **Repositories** registry, matched by URL.
Prune is disabled by default: deleting a manifest stops reconciling the object
but does not delete it unless prune is explicitly enabled. Ownership is tracked
in `gitops_managed`; deleting a config repository releases its objects without
deleting them. The UI shows a **GitOps** badge on owned objects and disables
their edit/delete controls; API responses include `managed_by`. Manual API edits
remain possible as an explicit override, but they are overwritten on the next
reconcile while the object is still managed.

The server runtime needs `git` and `openssh-client`; the container image ships
them. Each replica uses its own scratch mirror under
`/tmp/helios-gitops/replica-<id>/`, overridable with
`HELIOS_GITOPS_STATE_DIR`. See [Optional GitOps](docs/GITOPS.md) for the full
manifest reference, RBAC and limitations.

### Multiple server replicas

The server keeps no request state in process memory: operator sessions are
stored in the shared database, command claiming is an atomic database update,
and GitOps reconciles are guarded by a cluster-wide database lease.
Replicas can therefore sit behind a plain round-robin load balancer with no
sticky sessions.

Use PostgreSQL for any multi-replica deployment; SQLite is single-writer. The
Helm chart refuses `replicaCount > 1` with SQLite and mounts `/tmp` as
per-pod scratch space. A failed GitOps replica's lease expires after two
minutes and another replica takes over. See
[High availability](docs/HA.md).

## Components

- **`server/`** — Go. REST API + storage. `store.Open(dsn)` selects the
  backend: a plain path uses SQLite (`modernc.org/sqlite`, pure Go, no CGO),
  a `postgres://` URL uses **Postgres** (`pgx`; the same `store.Store`
  implementation is shared, with `?`→`$n` rebinding and `RETURNING id`
  inserts). Time columns are stored as RFC3339 TEXT on both backends.
  Environment override: `HELIOS_DB`. History is kept per
  `(instance, app, mode)`. Operator sessions and coordination leases live in
  the same database, so multiple stateless server replicas can share one
  PostgreSQL. An optional reconciler polls Git config repositories and applies
  `Project`/`Repository`/`Application`/`Assignment` manifests when GitOps is
  enabled.
- **`agent/`** — Go. Config via YAML or `HELIOS_*` env vars; resolves the AWS
  instance-id via IMDSv2 (falls back to a local fingerprint on non-EC2),
  keeps per-app local repo mirrors under `state_dir`, runs
  `ansible-playbook --check/apply` with `ANSIBLE_STDOUT_CALLBACK=json`
  (`ansible.posix` collection) and parses changed tasks into a diff view.
- **`ui/`** — React + Vite. Fleet Overview, Instances (cards/list/tree with bulk
  check/apply), instance detail (per-app drift tasks, output, run history),
  applications, repositories and Settings. Operator sign-in screen (SSO + local
  admin), permission-aware controls and live updates over SSE.
- **`examples/playbooks/demo/`** — the demo app (ensures a marker file, so drift
  is trivially demonstrable).

## API surface

Operator/UI (below). Agent endpoints are authenticated with a per-instance
bearer token (only a SHA-256 hash is stored server-side).

```
GET    /api/v1/health
GET    /api/v1/auth/realm                 # auth surface for the UI: {oidc, basic_admin}
GET    /api/v1/auth/login                 # → OIDC provider (PKCE), sets state cookie
GET    /api/v1/auth/callback              # OIDC callback → session cookie (helios_sess)
GET    /api/v1/auth/logout
GET    /api/v1/auth/me                    # identity + effective permissions (RBAC)
GET    /api/v1/instances                          # dashboard list (with per-app latest runs)
POST   /api/v1/instances          {name, project} # register → {instance, token} (token shown once)
GET    /api/v1/instances/{id}
PUT    /api/v1/instances/{id}      {name, project}   # rename / move project
DELETE /api/v1/instances/{id}
POST   /api/v1/instances/{id}/assign   {app_id}
DELETE /api/v1/instances/{id}/assign/{appId}
PUT    /api/v1/instances/{id}/assign/{appId}/autoheal   # {enabled} or {inherit} → per-assignment auto-sync override
PUT    /api/v1/instances/{id}/assign/{appId}/revision   # {revision: "<sha>" | ""} — rollback pin / track branch
POST   /api/v1/instances/{id}/{action}   {app_id}    # action ∈ check|apply — create a command
POST   /api/v1/bulk/commands      {action, instance_ids} # check/apply every assignment on each host
GET    /api/v1/instances/{id}/runs?mode=&limit=
GET    /api/v1/runs/{runId}/log       # run detail: output (json raw), output_text (readable), diff, resources
GET    /api/v1/events                 # SSE change stream (run, command)
GET    /api/v1/settings               # effective non-secret runtime configuration
PUT    /api/v1/settings/scanning       # fleet scan interval + jitter (persisted)
POST   /api/v1/settings/webhook/test   # deliver a test webhook event
GET    /api/v1/applications
GET    /api/v1/applications/{appId}
POST   /api/v1/applications
PUT    /api/v1/applications/{appId}
DELETE /api/v1/applications/{appId}
GET    /api/v1/repositories
POST   /api/v1/repositories
PUT    /api/v1/repositories/{repoId}
DELETE /api/v1/repositories/{repoId}
POST   /api/v1/repositories/{repoId}/check   # test Git connectivity

GET    /api/v1/projects
POST   /api/v1/projects          {name, repo_patterns}
PUT    /api/v1/projects/{projectId}
DELETE /api/v1/projects/{projectId}

GET    /api/v1/regions           # region catalog for instance forms
POST   /api/v1/regions           {name, description}
PUT    /api/v1/regions/{regionId}
DELETE /api/v1/regions/{regionId}

GET    /api/v1/config-repos
POST   /api/v1/config-repos      {name, url, branch, path, poll_interval, enabled, prune}
PUT    /api/v1/config-repos/{repoId}
DELETE /api/v1/config-repos/{repoId}
POST   /api/v1/config-repos/{repoId}/sync

GET    /api/v1/sync-windows
POST   /api/v1/sync-windows      {name, kind, app_id, timezone, days, start_min, end_min, enabled}
PUT    /api/v1/sync-windows/{windowId}
DELETE /api/v1/sync-windows/{windowId}

GET    /api/v1/audit?limit=&offset=&q=&method=&status=&user=&from=&to=
GET    /metrics                        # Prometheus text (public, IDs only)
```
> Repositories = the git-connections registry, referenced by applications via
> `repo_url` (ArgoCD model: register the repo, then point an app at it). It is
> **self-maintained** in lax-first mode: creating/updating an app with an
> unregistered URL auto-inserts a placeholder row, and `server` backfills rows
> for pre-existing apps at startup. Application bodies also accept
> `sync_interval` (seconds, `0` = agent `poll_interval`, minimum 10s otherwise).

POST   /api/v1/agent/checkin                          (Bearer) heartbeat → apps + commands
POST   /api/v1/agent/status                           (Bearer) run result
POST   /api/v1/agent/commands/{cmdId}/result          (Bearer) command completion

# Application variables (defaults ≈ group_vars) & per-host overrides (≈ host_vars)
GET    /api/v1/applications/{appId}/variables         # list — secrets redacted to "********"
PUT    /api/v1/applications/{appId}/variables         # {items:[{key,value,is_secret}]} full-replace
GET    /api/v1/instances/{id}/assign/{appId}/variables
PUT    /api/v1/instances/{id}/assign/{appId}/variables
```

Both `GET /api/v1/instances` and `GET /api/v1/instances/{id}/runs` are paginated
via `?limit=` (default 20 / 50, max 500) and `?offset=`. They return an
envelope: `{items, total, limit, offset}` so the UI can render Prev/Next.

### UI

- **Applications and Instances**: switchable **Topology / Cards / List**
  views, topology by default. The topology is a live hub → instances →
  applications map with SVG assignment edges colored by drift state and
  expand/collapse of long app lists.
- **List view**: ArgoCD-like status icon (green check = a `--check` would
  change nothing, red glyph = drift would change things), the **drifting
  component names**, commit, a per-assignment **Auto-sync switch**, and
  Sync / Check / **Diff** / **Logs** buttons.
- **Diff modal**: the **pre-apply diff** of the latest `--check` (+`--diff`)
  run — what a Sync would actually change. Also on every check run in the
  history.
- **Run log modal**: switchable views — **text** (readable PLAY/TASK/recap,
  default), **diff**, **json** (raw callback doc) and **resources** (the list
  of deployed endpoints, e.g. `file /tmp/…/state.txt`, `copy …`).
- **Instance detail**: per-app drift tasks + icon, run history (**paginated
  Prev/Next**) with Diff/Logs per run, and the same auto-sync toggle.
- **Variables / Secrets**: per-application key/value defaults (≈ `group_vars`)
  edited from the Applications list, **plus per-host overrides** (≈ `host_vars`)
  edited from the Instances row or instance detail (« Vars » / « Host vars »).
  The server merges legacy `vars` < app defaults < host overrides and hands the
  merged map to `ansible-playbook -e <json>` on every check/apply, so values feed
  straight into Jinja2 templates (e.g. an `app_name` var re-renders a `template:`
  file; changing it flips the next check to drift and autoheal converges).
  **Secret keys are write-only**: the operator API always returns the sentinel
  `********`, and submitting the sentinel (or an empty value) for a secret key
  keeps the previously stored value. Real production secrets are delegated to
  the machines / SSM and reach playbooks via lookups, not through this UI. See
  `examples/playbooks/demo/README.md` for a worked demo.
- **Run deduplication**: the periodic/repo/after-apply checks poll constantly,
  so a check whose state is identical to the last recorded one (**same status,
  summary, changed tasks and commit**) is **not stored** — the run history only
  shows state transitions and operator-triggered (`command`) runs. The wall-clock
  freshness of the check is kept in the per-assignment **`last_check_at`** field,
  exposed on each app in `GET /api/v1/instances` and shown in the UI (Last check).
- **Auto-sync override**: `autoheal_set:true` in the API means the value is an
  explicit override; otherwise it inherits the application default. `{inherit}`
  on the toggle endpoint clears the override.
- **GitOps**: register config repositories, enable/disable polling and prune,
  trigger a sync, and inspect last sync/commit/error and per-kind counts.
- **Command palette**: press **⌘K** (or Ctrl+K) anywhere to jump between pages
  and see keyboard shortcuts; scoped to the caller's RBAC permissions.
- **Toast notifications**: success/error/warn/info toasts replace inline banners
  and auto-dismiss.

## Operator authentication & RBAC

The operator/UI surface (everything under `/api/v1` except `health` and the
`/auth/*` entry points) requires authentication and is checked against an
ArgoCD-style RBAC policy.

**Identity** — two ways, both enabled at once if configured:

- local admin via HTTP Basic (`HELIOS_OPERATOR_USER`/`_PASSWORD`). The
  server refuses to start with the default `admin/admin` unless
  `HELIOS_ALLOW_WEAK_DEFAULT=1` is set (lab only).
- OpenID Connect via `HELIOS_OIDC_ISSUER`, `_CLIENT_ID`, `_CLIENT_SECRET`,
  `_GROUP_CLAIM` (default `groups`), `_SCOPES`, plus `-base-url`/`HELIOS_BASE_URL`
  for the callback redirect and a `-session-ttl` cookie lifetime (default 12h).
  Flow: `/api/v1/auth/login` → Authorization Code + PKCE → session cookie
  (`helios_sess`) → `/api/v1/auth/me` returns the identity and the
  effective `permissions` list the UI uses to enable/disable controls.

**Authorization** — RBAC is stored in the hub database and edited live from
**System → RBAC** (`/api/v1/rbac*`). `-rbac` / `HELIOS_RBAC_FILE` is only a
first-run bootstrap YAML of `p` (policy) and `g` (group→role binding) rules:

```yaml
policies:
  - "p, role:viewer, applications, get, *"
bindings:
  - "g, Engineering, role:readonly"   # Okta group → builtin read-only
  - "g, SRE, role:admin"
```

Built-in roles always exist: `role:admin` (every action on every resource) and
`role:readonly` (get on every resource). The local admin is bound to
`role:admin`. Rule objects may be `*` (all projects) or a project name; a
project-scoped rule never matches the global scope. Rules are a union (no deny
lists). Unauthenticated → `401`; unprivileged → `403`.

Route map (what each permission unlocks in the UI): `instances.get` list/detail,
`instances.create` register, `instances.update` assign/unassign/auto-sync,
`commands.create` Sync/Check and bulk actions, `runs.get` logs/diffs, plus the
natural `applications.*`, `repositories.*`, `projects.*`, `regions.*`,
`configrepos.*`, `windows.*`, `audit.get`, `settings.get` and `events.get`
pairs. `repositories.*`, `projects.*`, `regions.get`, `configrepos.*`,
`windows.*`, `audit.get` and `settings.*` are project-scoped or require the
global (`*`) object scope for writes.

## Install the hub

| Path | Best for | How |
|------|----------|-----|
| [one-command installer](deploy/install.sh) | any systemd Linux host, no Docker | [one-command install](docs/INSTALL.md#option-b--systemd-binary-no-containers) |
| [Docker Compose](deploy/compose/) | a single Linux VM | [published image + compose file](docs/INSTALL.md#option-a--single-host-docker-compose-recommended-for-a-first-install) |
| [Helm](helm/helios-server/) | Kubernetes / k3s | [Helm install](docs/INSTALL.md#option-c--kubernetes-helm) |

Bare metal, one command:

```sh
curl -fsSL https://github.com/SlimaineB/helios/releases/latest/download/install.sh \
  | sudo sh -s -- server \
      --base-url https://hub.example.com \
      --operator-password 'a-long-random-password'
```

The compose path stores SQLite in a volume by default and supports PostgreSQL
with an overlay. The systemd installer writes `/etc/helios/server.env` and
runs the server as the `helios` user. Helm supports an external Postgres,
Ingress/TLS and an existing operator secret.

Full instructions, TLS/reverse-proxy notes, backup/upgrade and the post-install
checklist: [docs/INSTALL.md](docs/INSTALL.md).

## Deploy agents (any Linux host)

1. In the hub UI, open **Instances → Register instance** and copy the token
   (shown once).
2. On the managed host, run:

   ```sh
   curl -fsSL https://github.com/SlimaineB/helios/releases/latest/download/install.sh \
     | sudo sh -s -- agent \
         --server https://hub.example.com \
         --token '<instance-token>'
   ```

3. Create the application (repo URL, revision, playbook path) and assign it to
   the instance.
4. Optional: use `deploy/ec2-user-data.yaml` for EC2 cloud-init, or
   `deploy/terraform/agent/` to manage instances as code.

The installer auto-detects apt/dnf/yum/zypper, installs `git`, `ansible-core`
and `ansible.posix`, writes `/etc/helios/agent.yaml`, and starts
`helios-agent.service`. Verify with `systemctl status helios-agent` and
`journalctl -u helios-agent -f`. Full guide:
[docs/INSTALL.md](docs/INSTALL.md#install-an-agent).

## Configuration

`server`: `-addr`, `-db` (sqlite file **or** `postgres://` URL), `-ui`,
`-base-url`, `-session-ttl`, `-rbac`, `-tls-cert`/`-tls-key`;
OIDC via `HELIOS_OIDC_*` env (see "Operator authentication & RBAC"
above). With `-base-url https://…` cookies are marked Secure. Webhooks:
`HELIOS_WEBHOOK_URL`, `HELIOS_WEBHOOK_SECRET`, `HELIOS_WEBHOOK_TIMEOUT`.
GitOps scratch state: `HELIOS_GITOPS_STATE_DIR` (default `/tmp/helios-gitops`).

`agent` (`/etc/helios/agent.yaml` or `HELIOS_*` env vars):

```yaml
server: http://hub:8080
token: <bootstrap token>
instance_id: ""            # empty → auto (EC2 metadata / local fingerprint)
state_dir: /var/lib/helios
poll_interval: 30s        # fallback cadence; hub Settings → Scanning overrides it
jitter_percent: 20        # spread checks/heartbeats by ±20% (0 disables)
max_concurrent_apps: 4    # parallel app reconciliations per pass
autoheal: true             # apply automatically when drift is detected
insecure_skip_verify: false
ansible_bin: ansible-playbook
```

Per-application cadence is set on the application (`sync_interval`, seconds;
`0` inherits the fleet scan interval). Operators can change the fleet-wide scan
interval and jitter in **Settings → Scanning**; agents adopt the policy at
their next checkin. `jitter_percent` (env
`HELIOS_JITTER_PERCENT`, default `20`, max `50`) spreads checks and heartbeats
so a fleet provisioned together does not stampede the hub. `max_concurrent_apps`
(env `HELIOS_MAX_CONCURRENT_APPS`, default `4`) bounds parallel reconciliations
per pass. Raise it on hosts with spare CPU; lower it on small instances, since
each Ansible run is a separate process.

## Documentation

- [Quickstart](docs/QUICKSTART.md) — install the hub and first agent.
- [Install](docs/INSTALL.md) — Docker, systemd and Kubernetes/Helm.
- [Airgap install](docs/AIRGAP.md) — offline bundles for Debian, Ubuntu and RHEL 9-compatible.
- [Optional GitOps](docs/GITOPS.md) — manifests, config repositories and reconciliation.
- [High availability](docs/HA.md) — stateless replicas, PostgreSQL and no sticky sessions.
- [Authentication & RBAC](docs/AUTH.md) — local admin, OIDC and policies.
- [Releases](docs/RELEASES.md) — GHCR images, binaries and tarballs.
- [Development](docs/DEVELOPMENT.md) — source build, demo, tests and docs build.
- [Testing](docs/TESTING.md) — unit, smoke, loop-safety, UI and capacity tests.
- [Capacity](docs/CAPACITY.md) — measured limits and `max_concurrent_apps` tuning.
- [k3s reference](docs/K3S.md) — full cluster walkthrough.
- [Demo playbook](examples/playbooks/demo/README.md) — revisions, vars, drift.

A `v*` tag publishes multi-arch images to GHCR and binaries/tarballs to a
GitHub Release via `.github/workflows/release.yml`; see [Releases](docs/RELEASES.md).

## Roadmap

- [x] Postgres backend (same `store.Store` implementation, `?`→`$n` dialect)
- [x] HTTP Basic auth for the operator UI/API (`HELIOS_OPERATOR_USER/PASSWORD`)
- [x] OIDC single sign-on (Authorization Code + PKCE, group claim → RBAC)
- [x] ArgoCD-style RBAC (`p`/`g` policies, builtin `role:admin`/`role:readonly`)
- [x] Git auth for private repos (per-connection creds via the Repositories registry)
- [x] Sync windows / maintenance freezes
- [x] Rollback by pinning an assignment to a commit
- [x] Webhook notifications, Prometheus metrics, operator audit log
- [x] Optional GitOps reconciliation from Git config repositories
- [x] Stateless, multi-replica server with DB sessions and GitOps leases
- [x] Projects with repository allowlists and project-scoped RBAC
- [x] Ignored drift patterns (`ignore_paths`)
- [ ] Filename-level diffs (not just changed-task names) from the `--diff` output
- [ ] SSE/websocket push so the UI updates without polling
- [ ] Jitter per agent to avoid stampeding `--check` waves
- [ ] Gitops for the hub itself (applications described as YAML in a repo)