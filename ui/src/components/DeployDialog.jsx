import { useMemo, useState } from 'react'
import { AlertTriangle, Network, Search, Server } from 'lucide-react'
import Modal from './Modal.jsx'

export default function DeployDialog({ app, mode, inventory, onClose, onConfirm, busy = false }) {
  const hosts = useMemo(() => {
    const byName = new Map()
    for (const group of inventory?.groups || []) {
      for (const host of group.hosts || []) {
        if (!host.name) continue
        if (!byName.has(host.name)) byName.set(host.name, { name: host.name, groups: [] })
        const entry = byName.get(host.name)
        if (group.name && !entry.groups.includes(group.name)) entry.groups.push(group.name)
      }
    }
    return [...byName.values()].sort((a, b) => a.name.localeCompare(b.name))
  }, [inventory])

  const [selected, setSelected] = useState(() => new Set(hosts.map((host) => host.name)))
  const [search, setSearch] = useState('')

  const filtered = useMemo(() => {
    const needle = search.trim().toLowerCase()
    if (!needle) return hosts
    return hosts.filter((host) => (
      host.name.toLowerCase().includes(needle)
      || host.groups.some((group) => group.toLowerCase().includes(needle))
    ))
  }, [hosts, search])

  const hasHosts = hosts.length > 0
  const allSelected = hasHosts && hosts.every((host) => selected.has(host.name))
  const count = selected.size
  const modeLabel = mode === 'apply' ? 'Apply' : 'Check'
  const sourceLabel = inventory?.inventory_source === 'hub' ? 'Helios-managed inventory' : 'Repository inventory'

  const toggle = (name) => {
    setSelected((current) => {
      const next = new Set(current)
      if (next.has(name)) next.delete(name)
      else next.add(name)
      return next
    })
  }

  const toggleAll = () => {
    setSelected(allSelected ? new Set() : new Set(hosts.map((host) => host.name)))
  }

  return (
    <Modal title={`${modeLabel} · ${app.name}`} onClose={onClose} className="deploy-modal">
      <div className="deploy-dialog">
        <div className="deploy-source">
          <Network size={14} />
          <span>{sourceLabel}</span>
          {inventory?.overridden && (
            <span className="inventory-pill warn">
              <AlertTriangle size={12} /> Not synced with repo
            </span>
          )}
        </div>

        {hasHosts ? (
          <>
            <div className="deploy-toolbar">
              <div className="inv-viz-search deploy-search">
                <Search size={14} />
                <input
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  placeholder="Filter hosts or groups…"
                  aria-label="Filter hosts"
                />
              </div>
              <button type="button" className="btn ghost small" onClick={toggleAll}>
                {allSelected ? 'Clear all' : 'Select all'}
              </button>
              <span className="muted sub deploy-count">{count} / {hosts.length} selected</span>
            </div>

            {filtered.length === 0 ? (
              <div className="deploy-empty muted">No host matches this filter.</div>
            ) : (
              <div className="deploy-hosts">
                {filtered.map((host) => {
                  const checked = selected.has(host.name)
                  return (
                    <label className={`deploy-host${checked ? ' selected' : ''}`} key={host.name}>
                      <input type="checkbox" checked={checked} onChange={() => toggle(host.name)} />
                      <Server size={14} className="deploy-host-icon" />
                      <span className="deploy-host-name mono">{host.name}</span>
                      <span className="deploy-host-groups">
                        {host.groups.map((group) => <span className="inv-chip" key={group}>{group}</span>)}
                      </span>
                    </label>
                  )
                })}
              </div>
            )}

            {mode === 'apply' && count !== hosts.length && (
              <div className="inventory-warning">
                <AlertTriangle size={14} />
                <span>Only the selected hosts will change. Other hosts in this inventory are left untouched.</span>
              </div>
            )}
          </>
        ) : (
          <div className="deploy-empty">
            <Server size={18} />
            <strong>No hosts to select</strong>
            <span className="muted">
              {inventory?.dynamic
                ? 'This inventory is dynamic, so hosts are resolved by the agent at run time. The run targets every host.'
                : 'The hub could not preview hosts for this inventory, so the run targets the inventory as-is.'}
            </span>
          </div>
        )}

        <div className="modal-foot deploy-foot">
          <span className="muted sub">
            {mode === 'apply' ? 'Ansible runs with the selected host limit.' : 'Drift is checked only on the selected hosts.'}
          </span>
          <button type="button" className="btn ghost" onClick={onClose} disabled={busy}>Cancel</button>
          <button
            type="button"
            className="btn primary"
            disabled={busy || (hasHosts && count === 0)}
            onClick={() => onConfirm(hasHosts ? [...selected] : [])}
          >
            {busy ? 'Queueing…' : (hasHosts ? `${modeLabel} ${count} host${count === 1 ? '' : 's'}` : `${modeLabel} all hosts`)}
          </button>
        </div>
      </div>
    </Modal>
  )
}
