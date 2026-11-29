import {
  Clock, Database, FileText, Gauge, GitBranch, KeyRound, Layers, MapPin,
  RefreshCw, Server, Settings as SettingsIcon, Terminal, TriangleAlert,
} from 'lucide-react'

export const NAV_GROUPS = [
  {
    id: 'fleet',
    label: 'Fleet',
    items: [
      { path: '/', label: 'Overview', icon: Gauge, perm: 'instances.get' },
      { path: '/instances', label: 'Instances', icon: Server, perm: 'instances.get' },
      { path: '/runners', label: 'Runners', icon: Terminal, perm: 'instances.get' },
    ],
  },
  {
    id: 'delivery',
    label: 'Delivery',
    items: [
      { path: '/repositories', label: 'Repositories', icon: GitBranch, perm: 'repositories.get' },
      { path: '/projects', label: 'Projects', icon: Layers, perm: 'projects.get' },
      { path: '/applications', label: 'Applications', icon: Database, perm: 'applications.get' },
    ],
  },
  {
    id: 'operations',
    label: 'Operations',
    items: [
      { path: '/drift', label: 'Drift', icon: TriangleAlert, perm: 'instances.get' },
      { path: '/gitops', label: 'GitOps', icon: RefreshCw, perm: 'configrepos.get' },
      { path: '/sync-windows', label: 'Sync windows', icon: Clock, perm: 'windows.get' },
    ],
  },
  {
    id: 'settings',
    label: 'Settings',
    items: [
      { path: '/regions', label: 'Regions', icon: MapPin, perm: 'regions.get' },
      { path: '/audit', label: 'Audit log', icon: FileText, perm: 'audit.get' },
      { path: '/rbac', label: 'RBAC', icon: KeyRound, perm: 'rbac.get' },
      { path: '/settings', label: 'Settings', icon: SettingsIcon, perm: 'settings.get' },
    ],
  },
]

export const NAV_ITEMS = NAV_GROUPS.flatMap((group) =>
  group.items.map((item) => ({ ...item, group: group.label }))
)
