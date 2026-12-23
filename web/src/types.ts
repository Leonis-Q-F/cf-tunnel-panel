export type Items<T> = { items: T[] }
export type Auth = {
  initialized: boolean
  authenticated: boolean
  username: string
  requires_setup_token: boolean
}
export type Info = {
  version: string
  os: string
  arch: string
  go_version: string
  cloudflared_available: boolean
  cloudflared_version: string
  data_dir: string
  active_local_runners: number
  total_configured_runners: number
  cloudflare_api_base_url: string
}
export type Audit = {
  id: number
  actor: string
  action: string
  resource_type: string
  resource_id: string
  detail: object
  created_at: string
}
export type Account = { id: string; name: string }
export type Profile = Account & {
  token_mask: string
  default_account_id: string
  is_active: boolean
  created_at: string
  updated_at: string
}
export type Zone = Account & { account_id: string; status: string }
export type PermissionResult = {
  feature: 'accounts' | 'zones' | 'tunnels' | 'dns'
  label: string
  required_access: 'read' | 'read_write'
  status:
    | 'readable'
    | 'read_write'
    | 'read_only'
    | 'read_write_unconfirmed'
    | 'partial'
    | 'denied'
    | 'untested'
    | 'error'
  read: 'allowed' | 'partial' | 'denied' | 'untested' | 'error'
  write: 'not_required' | 'allowed' | 'partial' | 'denied' | 'unconfirmed' | 'untested'
  scope: string
  detail: string
}
export type Verification = {
  profile_id?: string
  profile_name?: string
  is_active?: boolean
  token_type?: 'user' | 'account'
  policy_inspected?: boolean
  permissions?: PermissionResult[]
  token_status: string
  token_id: string
  accounts: Account[]
  zones: Zone[]
  capabilities: Record<string, boolean>
  warnings: string[]
}
export type Connector = {
  id: string
  client_id: string
  client_version: string
  origin_ip: string
  colo_name: string
  opened_at: string
  is_pending_reconnect: boolean
}
export type Mode = 'manage_only' | 'manage_and_run'
export type Runner = {
  boot_id: string
  mode: Mode
  status: 'stopped' | 'starting' | 'running' | 'backing_off' | 'error' | 'skipped_remote_active'
  auto_start: boolean
  allow_duplicate_connectors: boolean
  has_tunnel_token: boolean
  token_mask: string
  token_source: 'manual' | 'api' | 'none'
  pid: number
  started_at: string
  restart_count: number
  last_error: string
}
export type Connections = {
  connections_unknown?: boolean
  connections_warning?: string
  connectors: Connector[]
  active_connection_count: number
}
export type Tunnel = Connections & {
  id: string
  name: string
  account_id: string
  status: 'healthy' | 'degraded' | 'down' | 'inactive' | 'unknown'
  config_src: 'cloudflare' | 'local' | 'unknown' | ''
  remote_config: boolean
  created_at?: string | null
  conns_active_at: string
  conns_inactive_at: string
  runner?: Runner | null
}
export type TunnelList = Items<Tunnel> & {
  warnings: string[]
  profile_id: string
  profile_name: string
  account_id: string
  list_complete: boolean
  other_tunnel_types_count: number
}
export type Detail = { tunnel: Tunnel; config_state: Config; runner: Runner; backup_count: number }
export type Options = {
  no_tls_verify: boolean
  http_host_header: string
  origin_server_name: string
  connect_timeout: number
  tls_timeout: number
  keep_alive_timeout: number
  tcp_keep_alive: number
  keep_alive_connections: number
  disable_chunked_encoding: boolean
  http2_origin: boolean
  ca_pool: string
  no_happy_eyeballs: boolean
  proxy_type: string
}
export type Origin = { [K in keyof Options]?: Options[K] | null } & {
  unknown_fields?: object
  raw_duration_warnings?: string[]
}
export type Fallback = {
  hostname: string
  service: string
  origin_request: Origin
  unknown_fields: object
}
export type Rule = Fallback & { index: number; path: string }
export type Config = {
  account_id: string
  tunnel_id: string
  created_at: string
  source: 'cloudflare' | 'local' | 'unknown'
  readonly: boolean
  readonly_reason: string
  version: number | null
  config_hash: string
  base_snapshot_id: string
  is_empty_config: boolean
  rules: Rule[]
  catch_all: Fallback | null
  top_level_unknown_fields: string[]
  raw_config_redacted: object
}
export type Patch = {
  service?: string
  origin_request_patch?: Partial<Options>
  clear_origin_request_fields?: (keyof Options)[]
}
export type Operation =
  | { kind: 'initialize_empty' }
  | { kind: 'delete_rule'; index: number }
  | { kind: 'reorder_rules'; order: number[] }
  | { kind: 'update_catch_all'; catch_all: Patch }
  | ((
      | { kind: 'update_rule'; index: number; insert_at?: number }
      | { kind: 'add_rule'; insert_at: number }
    ) & { rule: Patch & { hostname?: string; path?: string } })
export type Diff = {
  has_changes: boolean
  summary: string
  rule_changes: {
    kind: string
    index: number
    hostname: string
    path: string
    before: unknown
    after: unknown
    description: string
  }[]
  unified_json_diff: string
}
export type Conflict = {
  base_config_hash: string
  remote_config_hash: string
  latest_config_state?: Config
  base_version: number | null
  remote_version: number | null
  remote_drift_diff: Diff | null
  proposed_vs_remote_diff?: Diff
}
export type Preview = Conflict & {
  proposed_config_hash: string
  remote_config_redacted?: { ingress?: object[] }
  proposed_config_redacted?: { ingress?: object[] }
  conflict: boolean
  diff: Diff
  warnings: string[]
}
export type Backup = {
  account_id: string
  tunnel_id: string
  config_hash: string
  id: number
  remote_version: number | null
  summary: string
  source: 'pre_update' | 'pre_rollback' | 'manual'
  actor: string
  rule_count: number
  created_at: string
}
export type BackupPreview = {
  backup: Backup
  can_rollback: boolean
  backup_config_redacted: object | null
  current_config_redacted: object
  current_version: number
  current_config_hash: string
  diff: Diff
}
export type DNSRecord = {
  id: string
  type: string
  name: string
  content: string
  proxied: boolean
  ttl: number
}
export type DNSResult = {
  normalized_hostname: string
  hostname: string
  zone_id: string
  zone_name: string
  status:
    | 'matched'
    | 'unproxied_match'
    | 'conflict_other_tunnel'
    | 'conflict_existing_record'
    | 'missing'
    | 'zone_not_found'
    | 'permission_denied'
    | 'invalid_hostname'
  can_create_cname: boolean
  message: string
  records: DNSRecord[]
}
export type LogEntry = {
  boot_id: string
  seq: number
  timestamp: string
  stream: string
  level: 'info' | 'warn' | 'error'
  message: string
}
export type Probe = {
  probe_location: 'container'
  note: string
  results: {
    is_catch_all?: boolean
    hostname: string
    path: string
    service: string
    protocol: string
    reachable: boolean
    latency_ms: number
    status_code: number
    tls_verified: boolean
    resolved_ip: string
    error: string
  }[]
}
