import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import {
  AlertTriangle,
  Braces,
  ArrowLeft,
  ClipboardCheck,
  ExternalLink,
  GitBranch,
  GitCommit,
  History,
  Info,
  Network,
  Pencil,
  Play,
  Plus,
  Server,
  Settings2,
  Trash2,
  Variable,
} from 'lucide-react'
import Badge from './Badge.jsx'
import GitOpsBadge, { managedByGitOps, managedTitle } from './GitOpsBadge.jsx'
import AutoHealChip from './AutoHealChip.jsx'
import HealthBadge from './HealthBadge.jsx'
import ConfirmDialog from './ConfirmDialog.jsx'
import CopyButton from './CopyButton.jsx'
import DeployDialog from './DeployDialog.jsx'
import InventoryVariables from './InventoryVariables.jsx'
import QuickMenu from './QuickMenu.jsx'
import TagList from './TagList.jsx'
import { api, projectLabel } from '../api/client.js'
import { toast } from '../components/Toast.jsx'

const shortRepo = (url = '') =>
  url.replace(/^https?:\/\//, '').replace(/^ssh:\/\//, '').replace(/\.git$/, '')

const appState = (assignment) => {
  if (assignment?.stuck) return 'stuck'
  const s = assignment?.latest_check?.status
  if (s === 'failed') return 'error'
  return s === 'ok' || s === 'drift' ? s : 'unknown'
}

const STATE_LABEL = {
  ok: 'Synced',
  drift: 'Drift',
  error: 'Failed',
  stuck: 'Stuck',
  unknown: 'No check',
}

const fmt = (t) => (t ? new Date(t).toLocaleString() : '—')

const varsToText = (vars = {}) => Object.entries(vars || {})
  .map(([key, value]) => {
    const text = typeof value === 'string' ? value : JSON.stringify(value)
    return `${key}=${/\s/.test(text) ? JSON.stringify(text) : text}`
  })
  .join(' ')

const textToVars = (text = '') => {
  const out = {}
  const re = /([^\s=]+)=("[^"]*"|'[^']*'|\S+)/g
  let match
  while ((match = re.exec(text))) {
    let value = match[2]
    if ((value.startsWith('"') && value.endsWith('"')) || (value.startsWith("'") && value.endsWith("'"))) {
      value = value.slice(1, -1)
    }
    out[match[1]] = value
  }
  return out
}

const toInventoryDrafts = (groups = []) => (groups || []).map((group) => ({
  name: group.name || '',
  varsText: varsToText(group.vars),
  childrenText: (group.children || []).join(', '),
  hosts: (group.hosts || []).map((host) => ({
    name: host.name || '',
    varsText: varsToText(host.vars),
  })),
}))

const toInventoryGroups = (drafts = []) => (drafts || []).map((group) => ({
  name: group.name.trim(),
  vars: textToVars(group.varsText),
  children: group.childrenText.split(',').map((c) => c.trim()).filter(Boolean),
  hosts: (group.hosts || []).map((host) => ({
    name: host.name.trim(),
    vars: textToVars(host.varsText),
  })),
}))

export default function ApplicationDetail({
  app,
  stats,
  repo,
  agents,
  agentsTotal = 0,
  availableAgents,
  availableTotal = 0,
  can,
  onEdit,
  onVars,
  onDelete,
  onHistory,
  onUnassign,
  onAssign,
}) {
  const [assignTo, setAssignTo] = useState('')
  const [assigning, setAssigning] = useState(false)
  const [toggling, setToggling] = useState(false)
  const [autoheal, setAutoheal] = useState(app.autoheal)
  const [inventory, setInventory] = useState(null)
  const [inventoryError, setInventoryError] = useState('')
  const [inventoryLoading, setInventoryLoading] = useState(false)
  const [draftGroups, setDraftGroups] = useState([])
  const [newGroup, setNewGroup] = useState('')
  const [savingInventory, setSavingInventory] = useState(false)
  const [showVariables, setShowVariables] = useState(false)
  const [runMode, setRunMode] = useState(null)
  const [runBusy, setRunBusy] = useState(false)
  const [resetOpen, setResetOpen] = useState(false)
  const [resetting, setResetting] = useState(false)
  const readOnly = managedByGitOps(app)

  useEffect(() => { setAutoheal(app.autoheal) }, [app.id, app.autoheal])

  useEffect(() => {
    let cancelled = false
    setInventory(null)
    setInventoryError('')
    if (!app.inventory_path && app.inventory_source !== 'hub') {
      setInventoryLoading(false)
      return () => { cancelled = true }
    }
    setInventoryLoading(true)
    api.applicationInventory(app.id)
      .then((data) => { if (!cancelled) setInventory(data) })
      .catch((e) => { if (!cancelled) setInventoryError(e.message || 'Failed to load inventory') })
      .finally(() => { if (!cancelled) setInventoryLoading(false) })
    return () => { cancelled = true }
  }, [app.id, app.inventory_path, app.inventory_source])

  useEffect(() => {
    setDraftGroups(toInventoryDrafts(inventory?.groups))
  }, [inventory])

  const toggleAppAutoHeal = async () => {
    if (readOnly || !can('applications', 'update') || toggling) return
    setToggling(true)
    try {
      await api.setAppAutoHeal(app.id, !autoheal)
      setAutoheal(!autoheal)
    } catch (e) {
      toast.error(e.message || 'Failed to update auto-apply')
    } finally {
      setToggling(false)
    }
  }
  const updateGroup = (index, patch) => {
    setDraftGroups((groups) => groups.map((group, i) => (i === index ? { ...group, ...patch } : group)))
  }
  const removeGroup = (index) => {
    setDraftGroups((groups) => groups.filter((_, i) => i !== index))
  }
  const addGroup = () => {
    const name = newGroup.trim()
    if (!name) return
    if (draftGroups.some((group) => group.name === name)) {
      toast.error('Group already exists')
      return
    }
    setDraftGroups((groups) => [...groups, { name, varsText: '', childrenText: '', hosts: [] }])
    setNewGroup('')
  }
  const updateHost = (groupIndex, hostIndex, patch) => {
    setDraftGroups((groups) => groups.map((group, gi) => (
      gi === groupIndex
        ? { ...group, hosts: group.hosts.map((host, hi) => (hi === hostIndex ? { ...host, ...patch } : host)) }
        : group
    )))
  }
  const addHost = (groupIndex) => {
    setDraftGroups((groups) => groups.map((group, gi) => (
      gi === groupIndex ? { ...group, hosts: [...group.hosts, { name: '', varsText: '' }] } : group
    )))
  }
  const removeHost = (groupIndex, hostIndex) => {
    setDraftGroups((groups) => groups.map((group, gi) => (
      gi === groupIndex ? { ...group, hosts: group.hosts.filter((_, hi) => hi !== hostIndex) } : group
    )))
  }
  const saveInventory = async () => {
    if (savingInventory) return
    setSavingInventory(true)
    try {
      const data = await api.saveApplicationInventory(app.id, toInventoryGroups(draftGroups))
      setInventory(data)
      toast.success(data.inventory_source === 'repo' ? 'Inventory override saved' : 'Inventory saved')
    } catch (e) {
      toast.error(e.message || 'Failed to save inventory')
    } finally {
      setSavingInventory(false)
    }
  }
  const resetInventory = async () => {
    if (resetting) return
    setResetting(true)
    try {
      await api.resetApplicationInventory(app.id)
      const data = await api.applicationInventory(app.id)
      setInventory(data)
      setResetOpen(false)
      toast.success(inventory?.inventory_source === 'hub' ? 'Inventory cleared' : 'Repository inventory restored')
    } catch (e) {
      toast.error(e.message || 'Failed to reset inventory')
    } finally {
      setResetting(false)
    }
  }

  const s = stats || { agents: 0, drift: 0, error: 0, stuck: 0 }
  const ssh = app.inventory_source === 'hub' || !!app.inventory_path
  const inventoryLabel = app.inventory_source === 'hub' ? 'Helios-managed' : (app.inventory_path || 'local')
  const unhealthy = s.error + s.stuck
  const health = unhealthy > 0
    ? 'failed'
    : s.agents === 0
      ? 'unknown'
      : s.drift > 0
        ? 'drift'
        : 'ok'
  const healthLabel = unhealthy > 0
    ? `${unhealthy} failed`
    : s.agents === 0
      ? 'Unassigned'
      : s.drift > 0
        ? `${s.drift} in drift`
        : 'Synced'

  const repoLabel = repo?.name && repo.name !== app.repo_url
    ? repo.name
    : shortRepo(app.repo_url)

  const assigned = (agents || [])
    .map((inst) => ({
      inst,
      assignment: (inst.apps || []).find(
        (a) => String(a.application?.id) === String(app.id),
      ),
    }))
    .filter(({ assignment }) => !!assignment)

  const available = availableAgents || []
  const inventoryGroups = inventory?.groups || []
  const inventoryHostCount = inventoryGroups
    .reduce((total, group) => total + (group.hosts?.length || 0), 0)

  const runNow = async (mode, hosts = []) => {
    setRunBusy(true)
    try {
      await api.runApplication(app.id, mode, hosts)
      const scope = hosts.length ? ` on ${hosts.length} host${hosts.length === 1 ? '' : 's'}` : ''
      toast.success(`${mode === 'apply' ? 'Apply' : 'Check'} queued${scope}`)
      setRunMode(null)
    } catch (e) {
      toast.error(e.message)
    } finally {
      setRunBusy(false)
    }
  }
  const startRun = (mode) => {
    const hasHosts = inventoryGroups.some((group) => (group.hosts || []).length > 0)
    if (!hasHosts || inventory?.dynamic) {
      runNow(mode)
      return
    }
    setRunMode(mode)
  }

  const assign = async () => {
    const inst = available.find((i) => i.id === assignTo)
    if (!inst || !onAssign) return
    setAssigning(true)
    try {
      await onAssign(inst)
      setAssignTo('')
    } finally {
      setAssigning(false)
    }
  }

  return (
    <section className="app-detail-page">
      <Link to="/applications" className="back-link">
        <ArrowLeft size={14} /> Back to applications
      </Link>

      <div className="detail-page-head">
        <div className="detail-page-title">
          <h1>{app.name}</h1>
          <div className="detail-chips">
            <HealthBadge state={health} label={healthLabel} size={16} />
            <span className="project-badge">{projectLabel(app.project)}</span>
            <GitOpsBadge obj={app} />
            <span className="detail-chip"><Server size={13} /> {s.agents} agent{s.agents === 1 ? '' : 's'}</span>
            <span className="detail-chip">{ssh ? 'SSH' : 'Local'}</span>
            <span className="detail-chip"><GitBranch size={13} /> {app.branch || '—'}</span>
            {s.revision && (
              <span className="detail-chip"><GitCommit size={13} /> {s.revision.slice(0, 7)}</span>
            )}
          </div>
        </div>
        <div className="detail-head-actions">
          {can('commands', 'create') && s.agents > 0 && (
            <>
              <button type="button" className="btn" onClick={() => startRun('apply')}>
                <Play size={15} /> Apply
              </button>
              <button type="button" className="btn ghost" onClick={() => startRun('check')}>
                <ClipboardCheck size={15} /> Check
              </button>
            </>
          )}
          <Link className="btn ghost" to={`/agents?app=${app.id}`}>
            <Server size={15} /> Open fleet
          </Link>
          <button type="button" className="btn ghost" disabled={readOnly || !can('applications', 'update')} title={managedTitle(app)} onClick={() => onEdit(app)}>
            <Pencil size={15} /> Edit
          </button>
          <button type="button" className="btn ghost" disabled={readOnly || !can('applications', 'update')} title={managedTitle(app)} onClick={() => onVars(app)}>
            <Variable size={15} /> Variables
          </button>
          <button type="button" className="btn ghost" onClick={() => onHistory(app)}>
            <History size={15} /> History
          </button>
          <button type="button" className="btn danger" disabled={readOnly || !can('applications', 'delete')} title={managedTitle(app)} onClick={() => onDelete(app)}>
            <Trash2 size={15} /> Delete
          </button>
        </div>
      </div>

      {ssh && (
        <div className="settings-note">
          <Server size={15} />
          <span>
            SSH mode: the agent runs the playbook against <span className="mono">{inventoryLabel}</span>.
            No agent is installed on the target hosts.
          </span>
        </div>
      )}

      <div className="host-setting-bar">
        <div className="host-setting-copy">
          <strong>Auto-apply on drift</strong>
          <span className="sub muted">Applies to every host unless the host disables auto-apply or sets a per-host override. Most restrictive wins.</span>
        </div>
        <AutoHealChip
          enabled={autoheal}
          scope="app"
          reason={autoheal
            ? 'Auto-apply is enabled for this application on every host (unless a host disables it)'
            : 'Auto-apply is disabled for this application on every host'}
        />
        <label className="switch" title={readOnly ? managedTitle(app) : `Auto-apply on drift is ${autoheal ? 'enabled' : 'disabled'} for every host`}>
          <input
            type="checkbox"
            checked={autoheal}
            disabled={readOnly || !can('applications', 'update') || toggling}
            onChange={() => toggleAppAutoHeal()}
          />
          <span className="slider" />
        </label>
      </div>

      <div className="stats">
        <div className="stat-card"><span className="stat-dot total" /><span className="stat-num">{s.agents}</span><span className="stat-label">Agents</span></div>
        <div className="stat-card"><span className="stat-dot ok" /><span className="stat-num">{s.synced}</span><span className="stat-label">Synced</span></div>
        <div className="stat-card"><span className="stat-dot drift" /><span className="stat-num">{s.drift}</span><span className="stat-label">Drift</span></div>
        <div className="stat-card"><span className="stat-dot error" /><span className="stat-num">{unhealthy}</span><span className="stat-label">Failed</span></div>
      </div>

      <details className="detail-panel" open>
        <summary><Settings2 size={15} /> Configuration</summary>
        <div className="detail-panel-body">
          <div className="host-detail-grid app-config-grid">
            <div className="detail detail-wide">
              <label>Repository</label>
              <div className="value repo-line">
                <CopyButton value={app.repo_url} size="small" title="Copy repository URL" />
                <span className="repo-label">{repoLabel}</span>
              </div>
              <span className="cell-sub mono">{app.repo_url}</span>
            </div>
            <div className="detail">
              <label>Playbook path</label>
              <div className="value mono">{app.path || '—'}</div>
            </div>
            <div className="detail">
              <label>Execution</label>
              <div className="value">{ssh ? 'SSH from agent' : 'Local on agent'}</div>
            </div>
            <div className="detail">
              <label>Tags</label>
              <div className="value">{(app.tags || []).length ? <TagList tags={app.tags} /> : <span className="mono">—</span>}</div>
            </div>
            <div className="detail">
              <label>Inventory</label>
              <div className="value mono">{inventoryLabel}</div>
            </div>
            <div className="detail">
              <label>Branch</label>
              <div className="value mono">{app.branch || '—'}</div>
            </div>
            <div className="detail">
              <label>Check interval</label>
              <div className="value">{app.sync_interval ? `${app.sync_interval}s` : 'inherit (0)'}</div>
            </div>
            <div className="detail">
              <label>Latest revision</label>
              <div className="value">
                <span className="mono"><GitCommit size={12} /> {s.revision ? s.revision.slice(0, 7) : '—'}</span>
                {s.revisionMsg && <span className="cell-sub">{s.revisionMsg}</span>}
              </div>
            </div>
            <div className="detail">
              <label>Last activity</label>
              <div className="value">{fmt(s.last_at)}</div>
            </div>
            <div className="detail">
              <label>Application ID</label>
              <div className="value mono">
                <CopyButton value={String(app.id)} label="" size="small" title="Copy application ID" />{app.id}
              </div>
            </div>
          </div>

          {app.ignore_paths && (
            <div className="detail-subsection">
              <label>Ignore drift paths</label>
              <pre className="output">{app.ignore_paths}</pre>
            </div>
          )}
        </div>
      </details>

      {(app.inventory_path || app.inventory_source === 'hub') && (
        <details className="detail-panel inventory-panel">
          <summary>
            <Network size={15} /> Inventory
            {inventoryGroups.length > 0 && (
              <span className="muted detail-count">
                {inventoryGroups.length} group{inventoryGroups.length === 1 ? '' : 's'} · {inventoryHostCount} host{inventoryHostCount === 1 ? '' : 's'}
              </span>
            )}
            {inventory?.overridden && (
              <span className="inventory-pill warn inventory-summary-pill">
                <AlertTriangle size={12} /> Not synced with repo
              </span>
            )}
          </summary>
          <div className="detail-panel-body">
            {inventoryLoading && <p className="muted inventory-loading">Loading inventory…</p>}
            {inventoryError && <div className="error">{inventoryError}</div>}
            {inventory && (
              <div className="inventory-content">
                <div className="inventory-source">
                  <span className={`inventory-source-icon ${inventory.inventory_source === 'hub' ? 'hub' : 'repo'}`}>
                    {inventory.inventory_source === 'hub' ? <Network size={16} /> : <GitBranch size={16} />}
                  </span>
                  <div className="inventory-source-copy">
                    <strong>
                      {inventory.inventory_source === 'hub'
                        ? 'Helios-managed inventory'
                        : (inventory.source || app.inventory_path || 'Repository inventory')}
                    </strong>
                    <span className="sub muted">
                      {inventory.inventory_source === 'hub'
                        ? 'Maintained here and sent to assigned agents, which run Ansible over SSH.'
                        : inventory.overridden
                          ? 'Stored in Helios and different from the repository inventory. Agents use this override until it is reset.'
                          : inventory.dynamic
                            ? `Dynamic inventory resolved by the agent at run time${app.inventory_path ? ` · ${app.inventory_path}` : ''}.`
                            : `Read from the repository${app.inventory_path ? ` · ${app.inventory_path}` : ''}.`}
                    </span>
                  </div>
                  <div className="inventory-source-meta">
                    <span className="inventory-pill"><Network size={12} /> {inventoryGroups.length} groups</span>
                    <span className="inventory-pill"><Server size={12} /> {inventoryHostCount} hosts</span>
                    {inventory.commit && <span className="inventory-pill mono" title="Inventory revision">{inventory.commit.slice(0, 7)}</span>}
                    {inventory.overridden && (
                      <span className="inventory-pill warn" title="This inventory is stored in Helios and differs from the repository">
                        <AlertTriangle size={12} /> Not synced with repo
                      </span>
                    )}
                    <button type="button" className="btn ghost small" onClick={() => setShowVariables(true)}>
                      <Braces size={13} /> Variables
                    </button>
                  </div>
                </div>

                {(inventory.warnings || []).map((warning) => (
                  <div className="inventory-warning" key={warning}>
                    <AlertTriangle size={14} /> <span>{warning}</span>
                  </div>
                ))}

                {inventory.inventory_source !== 'hub' && inventory.dynamic && (
                  <div className="inventory-dynamic">
                    <Info size={14} />
                    <div>
                      <strong>Dynamic inventory</strong>
                      <p className="muted">Hosts are resolved by the agent when Ansible runs. The hub cannot preview them.</p>
                      {(inventory.dynamic_files || []).length > 0 && (
                        <ul className="mono">
                          {inventory.dynamic_files.map((file) => <li key={file}>{file}</li>)}
                        </ul>
                      )}
                    </div>
                  </div>
                )}

                {inventory.editable && !readOnly ? (
                  <div className="inventory-editor">
                    {draftGroups.length === 0 ? (
                      <div className="inventory-empty">
                        <Network size={20} />
                        <strong>No groups yet</strong>
                        <span className="muted">Add a group, then list the hosts Ansible should manage.</span>
                      </div>
                    ) : (
                      <div className="inventory-groups">
                        {draftGroups.map((group, gi) => (
                          <section className="inv-group" key={gi}>
                            <header className="inv-group-head">
                              <span className="inv-group-marker" aria-hidden="true" />
                              <input
                                className="inv-group-name"
                                value={group.name}
                                onChange={(e) => updateGroup(gi, { name: e.target.value })}
                                placeholder="Group name"
                                aria-label="Group name"
                              />
                              <span className="inv-group-count">
                                {group.hosts.length} host{group.hosts.length === 1 ? '' : 's'} · {Object.keys(textToVars(group.varsText)).length} var{Object.keys(textToVars(group.varsText)).length === 1 ? '' : 's'}
                              </span>
                              <button
                                type="button"
                                className="inv-icon-btn"
                                title="Remove group"
                                aria-label={`Remove group ${group.name || gi + 1}`}
                                onClick={() => removeGroup(gi)}
                              >
                                <Trash2 size={14} />
                              </button>
                            </header>
                            <div className="inv-group-fields">
                              <label>
                                <span>Children</span>
                                <input
                                  value={group.childrenText}
                                  onChange={(e) => updateGroup(gi, { childrenText: e.target.value })}
                                  placeholder="base, dbservers"
                                />
                              </label>
                              <label>
                                <span>Group vars</span>
                                <input
                                  value={group.varsText}
                                  onChange={(e) => updateGroup(gi, { varsText: e.target.value })}
                                  placeholder="ansible_user=deploy"
                                />
                              </label>
                            </div>
                            <div className="inv-hosts">
                              <div className="inv-hosts-head"><span>Host</span><span>Variables</span><span /></div>
                              {group.hosts.length === 0 ? (
                                <div className="inv-hosts-empty">No hosts in this group yet.</div>
                              ) : (
                                group.hosts.map((host, hi) => (
                                  <div className="inv-host-row" key={hi}>
                                    <input
                                      value={host.name}
                                      onChange={(e) => updateHost(gi, hi, { name: e.target.value })}
                                      placeholder="web-1"
                                      aria-label="Host name"
                                    />
                                    <input
                                      value={host.varsText}
                                      onChange={(e) => updateHost(gi, hi, { varsText: e.target.value })}
                                      placeholder="ansible_host=10.0.0.11 ansible_user=deploy"
                                      aria-label="Host vars"
                                    />
                                    <button
                                      type="button"
                                      className="inv-icon-btn"
                                      title="Remove host"
                                      aria-label={`Remove host ${host.name || hi + 1}`}
                                      onClick={() => removeHost(gi, hi)}
                                    >
                                      <Trash2 size={14} />
                                    </button>
                                  </div>
                                ))
                              )}
                              <button type="button" className="btn ghost small inv-add-host" onClick={() => addHost(gi)}>
                                <Plus size={13} /> Add host
                              </button>
                            </div>
                          </section>
                        ))}
                      </div>
                    )}
                    <div className="inventory-add-group">
                      <input
                        value={newGroup}
                        onChange={(e) => setNewGroup(e.target.value)}
                        placeholder="New group name"
                        aria-label="New group name"
                      />
                      <button type="button" className="btn ghost" onClick={addGroup}>
                        <Plus size={14} /> Add group
                      </button>
                    </div>
                    <div className="inventory-savebar">
                      <span className="sub muted">
                        {inventory.inventory_source === 'repo'
                          ? 'Saving stores a Helios override that replaces the repository inventory for agents.'
                          : 'Agents pick up changes on their next check-in.'}
                      </span>
                      <div className="inventory-savebar-actions">
                        {inventory.inventory_source === 'repo' && inventory.overridden && (
                          <button type="button" className="btn ghost" onClick={() => setResetOpen(true)} disabled={savingInventory || resetting}>
                            Reset to repo
                          </button>
                        )}
                        <button type="button" className="btn primary" onClick={saveInventory} disabled={savingInventory || resetting}>
                          {savingInventory ? 'Saving…' : inventory.inventory_source === 'repo' ? 'Save override' : 'Save inventory'}
                        </button>
                      </div>
                    </div>
                  </div>
                ) : (
                  <div className="inventory-readonly">
                    {inventoryGroups.length === 0 ? (
                      !inventoryLoading && !inventory.dynamic && !(inventory.warnings || []).length && (
                        <div className="inventory-empty">
                          <Network size={20} />
                          <strong>No hosts parsed</strong>
                          <span className="muted">This inventory does not expose any hosts to the hub.</span>
                        </div>
                      )
                    ) : (
                      <div className="inventory-groups">
                        {inventoryGroups.map((group) => (
                          <section className="inv-group inv-group-read" key={group.name}>
                            <header className="inv-group-head">
                              <span className="inv-group-marker" aria-hidden="true" />
                              <h4 className="inv-group-name">{group.name}</h4>
                              <span className="inv-group-count">
                                {group.hosts?.length || 0} host{(group.hosts?.length || 0) === 1 ? '' : 's'} · {Object.keys(group.vars || {}).length} var{Object.keys(group.vars || {}).length === 1 ? '' : 's'}
                              </span>
                              {(group.children || []).length > 0 && (
                                <span className="inv-children">
                                  {(group.children || []).map((child) => <span className="inv-chip" key={child}>{child}</span>)}
                                </span>
                              )}
                            </header>
                            {(group.hosts || []).length === 0 ? (
                              <div className="inv-hosts-empty">No hosts in this group.</div>
                            ) : (
                              <div className="inv-hosts">
                                <div className="inv-hosts-head"><span>Host</span><span>Connection</span></div>
                                {(group.hosts || []).map((host) => {
                                  const vars = host.vars || {}
                                  const target = vars.ansible_host
                                    ? `${vars.ansible_host}${vars.ansible_port ? `:${vars.ansible_port}` : ''}`
                                    : (vars.ansible_port ? `:${vars.ansible_port}` : '')
                                  const connection = vars.ansible_user && target
                                    ? `${vars.ansible_user}@${target}`
                                    : (target || vars.ansible_user || '')
                                  return (
                                    <div className="inv-host-row inv-host-read" key={host.name}>
                                      <span className="mono">{host.name}</span>
                                      <span className="muted mono">{connection || '—'}</span>
                                    </div>
                                  )
                                })}
                              </div>
                            )}
                          </section>
                        ))}
                      </div>
                    )}
                  </div>
                )}
              </div>
            )}
          </div>
        </details>
      )}

      <h2 className="detail-section-heading">
        <Server size={16} /> Assigned agents
        <span className="muted detail-count">{assigned.length}</span>
      </h2>

      {onAssign && available.length > 0 && (
        <div className="filters">
          <label htmlFor="assign-agent">Assign agent</label>
          <select
            id="assign-agent"
            value={assignTo}
            disabled={readOnly}
            title={managedTitle(app)}
            onChange={(e) => setAssignTo(e.target.value)}
          >
            <option value="">Choose an agent…</option>
            {available.map((inst) => (
              <option key={inst.id} value={inst.id}>
                {inst.name} · {projectLabel(inst.project)}
              </option>
            ))}
          </select>
          <button
            type="button"
            className="btn"
            disabled={!assignTo || assigning || readOnly || !can('agents', 'update')}
            title={managedTitle(app)}
            onClick={assign}
          >
            {assigning ? 'Assigning…' : 'Assign'}
          </button>
          {availableTotal > available.length && (
            <span className="sub muted">Showing the first {available.length} of {availableTotal} choices.</span>
          )}
        </div>
      )}

      {assigned.length === 0 ? (
        <div className="empty">
          <p className="muted">This application is not assigned to any agent yet.</p>
        </div>
      ) : (
        <>
          <div className="table-wrap app-agents-table">
            <table className="grid">
              <thead>
                <tr>
                  <th>Agent</th>
                  <th style={{ width: '160px' }}>Project</th>
                  <th style={{ width: '120px' }}>State</th>
                  <th style={{ width: '190px' }}>Last check</th>
                  <th style={{ width: '56px' }} aria-label="Actions" />
                </tr>
              </thead>
              <tbody>
                {assigned.map(({ inst, assignment }) => {
                  const state = appState(assignment)
                  const assignmentReadOnly = readOnly || managedByGitOps(assignment)
                  return (
                    <tr key={inst.id}>
                      <td>
                        <div className="cell-title">
                          <Link className="entity-link" to={`/agents/${inst.id}`}>
                            <strong>{inst.name}</strong>
                          </Link>
                          <span className="cell-sub mono">{inst.id}</span>
                          <GitOpsBadge obj={assignment} />
                        </div>
                      </td>
                      <td><span className="project-badge">{projectLabel(inst.project)}</span></td>
                      <td><Badge state={state} label={STATE_LABEL[state]} small /></td>
                      <td className="muted">{fmt(assignment.last_check_at || assignment.latest_check?.finished_at)}</td>
                      <td>
                        <QuickMenu
                          label={`Actions for ${inst.name}`}
                          items={[
                            {
                              label: state === 'drift' ? 'Review drift' : 'Open agent',
                              icon: ExternalLink,
                              to: `/agents/${inst.id}`,
                            },
                            onUnassign ? { separator: true } : null,
                            onUnassign
                              ? {
                                  label: 'Unassign application',
                                  icon: Trash2,
                                  danger: true,
                                  disabled: assignmentReadOnly || !can('agents', 'update'),
                                  title: managedTitle(assignment) || managedTitle(app),
                                  onClick: () => onUnassign(inst),
                                }
                              : null,
                          ]}
                        />
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
          {agentsTotal > assigned.length && (
            <p className="table-note muted">
              Showing {assigned.length} of {agentsTotal} assigned agents. Open the Agents view to page through all of them.
            </p>
          )}
        </>
      )}

      {showVariables && inventory && (
        <InventoryVariables app={app} inventory={inventory} onClose={() => setShowVariables(false)} />
      )}

      {runMode && (
        <DeployDialog
          app={app}
          mode={runMode}
          inventory={inventory}
          busy={runBusy}
          onClose={() => { if (!runBusy) setRunMode(null) }}
          onConfirm={(hosts) => runNow(runMode, hosts)}
        />
      )}

      {resetOpen && (
        <ConfirmDialog
          open
          title="Reset inventory override?"
          message="Helios will discard the stored override and agents will use the repository inventory again."
          variant="warn"
          onCancel={() => { if (!resetting) setResetOpen(false) }}
          onConfirm={resetInventory}
        />
      )}

    </section>
  )
}
