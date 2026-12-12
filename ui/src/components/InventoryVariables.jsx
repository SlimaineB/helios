import { useMemo, useState } from 'react'
import { Braces, Search, Server } from 'lucide-react'
import Modal from './Modal.jsx'
import CopyButton from './CopyButton.jsx'

const valueText = (value) => {
  if (typeof value === 'string') return value
  if (value === null || value === undefined) return ''
  try {
    return JSON.stringify(value)
  } catch {
    return String(value)
  }
}

const sortGroups = (groups, depth) => [...groups].sort((a, b) => (
  depth(a.name) - depth(b.name) || a.name.localeCompare(b.name)
))

export default function InventoryVariables({ app, inventory, onClose }) {
  const groups = inventory?.groups || []
  const [groupMode, setGroupMode] = useState('effective')
  const [search, setSearch] = useState('')

  const index = useMemo(() => {
    const byName = new Map(groups.map((group) => [group.name, group]))
    const parents = new Map()
    const depthCache = new Map()
    for (const group of groups) {
      for (const child of group.children || []) {
        if (!parents.has(child)) parents.set(child, [])
        parents.get(child).push(group.name)
      }
    }
    const depth = (name, seen = new Set()) => {
      if (depthCache.has(name)) return depthCache.get(name)
      if (seen.has(name)) return 0
      const list = parents.get(name) || []
      const next = new Set(seen).add(name)
      const value = list.length === 0 ? 0 : 1 + Math.max(...list.map((parent) => depth(parent, next)))
      depthCache.set(name, value)
      return value
    }
    const visit = (name, out, seen) => {
      if (seen.has(name) || !byName.has(name)) return
      seen.add(name)
      out.push(name)
      for (const parent of parents.get(name) || []) visit(parent, out, seen)
    }
    const chain = (names) => {
      const out = []
      const seen = new Set()
      for (const name of names) visit(name, out, seen)
      return sortGroups(out.map((name) => byName.get(name)).filter(Boolean), depth)
    }
    return { byName, parents, depth, ordered: sortGroups(groups, depth), chain }
  }, [groups])

  const firstGroup = groups.find((group) => (group.hosts || []).length > 0) || groups[0]
  const [selected, setSelected] = useState(() => {
    if (!firstGroup) return null
    const host = (firstGroup.hosts || [])[0]
    return host ? { type: 'host', name: host.name, group: firstGroup.name } : { type: 'group', name: firstGroup.name }
  })

  const selectedGroup = selected?.type === 'group' ? index.byName.get(selected.name) : null
  const hostChain = useMemo(() => {
    if (selected?.type !== 'host') return []
    const direct = groups
      .filter((group) => (group.hosts || []).some((host) => host.name === selected.name))
      .map((group) => group.name)
    return index.chain(direct)
  }, [groups, index, selected])

  const vars = useMemo(() => {
    if (!selected) return []
    const merged = new Map()
    if (selected.type === 'host') {
      for (const group of hostChain) {
        for (const [key, value] of Object.entries(group.vars || {})) {
          merged.set(key, { key, value, source: group.name, kind: 'group' })
        }
      }
      for (const group of hostChain) {
        const host = (group.hosts || []).find((item) => item.name === selected.name)
        for (const [key, value] of Object.entries(host?.vars || {})) {
          merged.set(key, { key, value, source: 'host', kind: 'host', group: group.name })
        }
      }
    } else {
      const chain = groupMode === 'direct' ? [selectedGroup] : index.chain([selected.name])
      for (const group of chain) {
        if (!group) continue
        for (const [key, value] of Object.entries(group.vars || {})) {
          merged.set(key, { key, value, source: group.name, kind: 'group' })
        }
      }
    }
    return [...merged.values()].sort((a, b) => a.key.localeCompare(b.key))
  }, [groupMode, hostChain, index, selected, selectedGroup])

  const filtered = useMemo(() => {
    const needle = search.trim().toLowerCase()
    if (!needle) return vars
    return vars.filter((item) => (
      item.key.toLowerCase().includes(needle)
      || valueText(item.value).toLowerCase().includes(needle)
      || item.source.toLowerCase().includes(needle)
    ))
  }, [search, vars])

  const asObject = useMemo(() => {
    const out = {}
    for (const item of vars) out[item.key] = item.value
    return out
  }, [vars])

  const title = selected?.type === 'host'
    ? `Host variables · ${selected.name}`
    : selected
      ? `Group variables · ${selected.name}`
      : 'Inventory variables'

  return (
    <Modal title={`Inventory variables · ${app.name}`} onClose={onClose} wide>
      <div className="inv-viz">
        <aside className="inv-viz-tree">
          <div className="inv-viz-tree-head">
            <Braces size={14} /> Groups
            <span className="muted">{groups.length}</span>
          </div>
          <div className="inv-viz-tree-list">
            {index.ordered.map((group) => (
              <button
                type="button"
                key={group.name}
                className={`inv-viz-group${selected?.type === 'group' && selected.name === group.name ? ' active' : ''}${selected?.type === 'host' && hostChain.some((item) => item.name === group.name) ? ' in-path' : ''}`}
                style={{ paddingLeft: `${10 + index.depth(group.name) * 14}px` }}
                onClick={() => setSelected({ type: 'group', name: group.name })}
              >
                <span className="inv-viz-dot" />
                <span className="inv-viz-name">{group.name}</span>
                <span className="inv-viz-count">{(group.hosts || []).length}</span>
              </button>
            ))}
            {groups.length === 0 && <p className="muted inv-viz-empty">No groups.</p>}
          </div>
        </aside>

        <section className="inv-viz-detail">
          {!selected ? (
            <div className="inventory-empty">
              <Braces size={20} />
              <strong>No inventory data</strong>
              <span className="muted">This application has no groups or variables to inspect.</span>
            </div>
          ) : (
            <>
              <div className="inv-viz-detail-head">
                <div>
                  <span className="inv-viz-kicker">{selected.type === 'host' ? 'Host' : 'Group'}</span>
                  <h3>{selected.name}</h3>
                  <span className="inv-viz-sub">
                    {selected.type === 'host'
                      ? `${hostChain.map((group) => group.name).join(' → ')} → host vars`
                      : `${(selectedGroup?.hosts || []).length} host${(selectedGroup?.hosts || []).length === 1 ? '' : 's'} · ${Object.keys(selectedGroup?.vars || {}).length} direct var${Object.keys(selectedGroup?.vars || {}).length === 1 ? '' : 's'}`}
                  </span>
                </div>
                <div className="inv-viz-actions">
                  {selected.type === 'group' && (
                    <div className="inv-viz-toggle" role="group" aria-label="Variable scope">
                      <button type="button" className={groupMode === 'effective' ? 'active' : ''} onClick={() => setGroupMode('effective')}>Effective</button>
                      <button type="button" className={groupMode === 'direct' ? 'active' : ''} onClick={() => setGroupMode('direct')}>Direct</button>
                    </div>
                  )}
                  <CopyButton value={JSON.stringify(asObject, null, 2)} label="Copy JSON" title={`Copy ${title} as JSON`} />
                </div>
              </div>

              {selected.type === 'group' && (
                <>
                  {(selectedGroup?.children || []).length > 0 && (
                    <div className="inv-viz-section">
                      <span className="inv-viz-label">Children</span>
                      <div className="inv-viz-chips">
                        {selectedGroup.children.map((child) => <span className="inv-chip" key={child}>{child}</span>)}
                      </div>
                    </div>
                  )}
                  <div className="inv-viz-section">
                    <span className="inv-viz-label">Hosts</span>
                    {(selectedGroup?.hosts || []).length === 0 ? (
                      <p className="muted inv-viz-empty">No hosts directly in this group.</p>
                    ) : (
                      <div className="inv-viz-chips">
                        {selectedGroup.hosts.map((host) => (
                          <button
                            type="button"
                            key={host.name}
                            className={`inv-viz-host${selected.type === 'host' && selected.name === host.name ? ' active' : ''}`}
                            onClick={() => setSelected({ type: 'host', name: host.name, group: selectedGroup.name })}
                          >
                            <Server size={12} /> {host.name}
                            {Object.keys(host.vars || {}).length > 0 && <span className="inv-viz-host-dot" title="Has host variables" />}
                          </button>
                        ))}
                      </div>
                    )}
                  </div>
                </>
              )}

              {selected.type === 'host' && (
                <div className="inv-viz-section">
                  <span className="inv-viz-label">Precedence</span>
                  <div className="inv-viz-chips">
                    {hostChain.map((group) => <span className="inv-chip" key={group.name}>{group.name}</span>)}
                    <span className="inv-chip host">host vars</span>
                  </div>
                </div>
              )}

              <div className="inv-viz-toolbar">
                <div className="inv-viz-search">
                  <Search size={14} />
                  <input
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    placeholder="Filter variables, values or sources…"
                    aria-label="Filter inventory variables"
                  />
                </div>
                <span className="muted inv-viz-total">{filtered.length} / {vars.length} variables</span>
              </div>

              {filtered.length === 0 ? (
                <div className="inventory-empty">
                  <Braces size={20} />
                  <strong>{vars.length === 0 ? 'No variables' : 'No matching variables'}</strong>
                  <span className="muted">
                    {vars.length === 0
                      ? (selected.type === 'host' ? 'Neither the host nor its groups define variables.' : 'This group does not define variables.')
                      : 'Try a different filter.'}
                  </span>
                </div>
              ) : (
                <div className="inv-var-table-wrap">
                  <table className="inv-var-table">
                    <thead>
                      <tr>
                        <th>Variable</th>
                        <th>Value</th>
                        <th>Source</th>
                      </tr>
                    </thead>
                    <tbody>
                      {filtered.map((item) => (
                        <tr key={item.key}>
                          <td className="mono"><code>{item.key}</code></td>
                          <td className="mono inv-var-value">{valueText(item.value) || <span className="muted">empty</span>}</td>
                          <td>
                            <span className={`inv-var-source ${item.kind}`}>
                              {item.kind === 'host' ? 'host' : `${item.source} group`}
                            </span>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </>
          )}
        </section>
      </div>
    </Modal>
  )
}
