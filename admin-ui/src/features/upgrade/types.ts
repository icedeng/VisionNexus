export interface Target {
  version: string
  build: string
  mode: string
  os: string
  architecture: string
  database: string
  schema: string
  required_schema: string
}

export interface Release {
  id: string
  version: string
  architecture: string
  os: string
  blocked_reason?: string
  artifact_type?: string
  build?: string
  from_versions: string[]
  replaces_version?: string
  published_at?: string
  impact?: string
  grade?: string
  schema_to?: string
  notes?: string
  sha256?: string
  size?: number
}

export interface Package extends Release {
  format: number
  source?: string
  image_sha256?: string
  image_size?: number
  key_id?: string
}

export interface Task {
  id: string
  version: string
  previous_version: string
  phase: string
  message: string
  actor?: string
  build?: string
  sha256?: string
  source?: string
  backup?: string
  backup_pruned_at?: string
  started_at: string
  updated_at: string
  policy_version?: number
  resolved_by?: string
  resolution?: string
  events?: { time: string; phase: string; message: string }[]
}

export interface StoragePolicy {
  backup_keep: number
  package_keep: number
  image_keep: number
  history_keep: number
}
export interface StorageUsage {
  count: number
  bytes: number
  removable: number
  removable_bytes: number
}
export interface CleanupResult {
  time: string
  actor: string
  removed: number
  message: string
}
export interface StorageReport {
  backups: StorageUsage
  packages: StorageUsage
  images: StorageUsage
  history: StorageUsage
  last_cleanup?: CleanupResult
  token?: string
  warning?: string
}

export interface Policy {
  version: number
  actor: string
  updated_at: string
  source: 'official' | 'github' | 'private' | 'offline'
  root: string
  channel: 'stable' | 'beta'
  auto_check: boolean
  check_time: string
  check_schedule?: 'none' | 'daily' | 'weekly' | 'interval'
  check_weekday?: number
  interval_minutes?: number
  check_on_login?: boolean
  check_on_startup?: boolean
  backup_keep?: number
  storage?: StoragePolicy
  notify: boolean
  auto_download: boolean
  auto_install: boolean
  zone: string
  start: string
  end: string
}

export interface Preflight extends Target {
  preflight_id: string
  package_id: string
  expires_at: string
  activity: { previews: number; streams: number; voice: number; recordings: number; evidence: number; downloads: number; known: boolean }
  target_version: string
  backup: string
  impact: string
  blocked_reasons?: string[]
}

export interface Artifact extends Release {
  purpose: 'manual' | 'agent'
  path: string
  size: number
  sha256: string
}
export interface Download {
  id: string
  phase: 'downloading' | 'verifying' | 'succeeded' | 'failed'
  bytes: number
  size: number
  message: string
  version: string
}
export interface Environment extends Target {
  agent_state: 'unconfigured' | 'unavailable' | 'legacy' | 'ready' | 'unsupported'
  agent_version?: string
  capabilities: Record<string, boolean>
  blocked_reasons: Record<string, string[]>
  last_checked_at?: string
  check_error?: string
  updates?: Artifact[]
  notifications?: { time: string; message: string }[]
  policy: Policy
  credential_configured: boolean
  next_window?: string
  downloads?: Download[]
  history?: Task[]
}
export interface Status {
  max_upload_bytes: number
  releases?: Package[]
  task?: Task
}
export interface TaskPage { items?: Task[]; total: number }
