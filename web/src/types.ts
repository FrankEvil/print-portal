export interface Printer {
  id: number
  name: string
  model: string
  queue: string
  is_default: boolean
  state: string
  state_reasons: string[]
}

export interface AdminPrinter {
  id: number
  name: string
  model: string
  ppd_queue: string
  raw_queue: string
  device_uri: string
  ppd_file: string
  ipp_user: string
  is_default: boolean
  is_shared: boolean
  allow_discovery: boolean
  airprint_enabled: boolean
  anti_clog_enabled: boolean
  anti_clog_idle_days: number
  anti_clog_window: string
  anti_clog_last_at: string
  anti_clog_last_error: string
  state: string
  state_reasons: string[]
  accepting: boolean
  queue_length: number
  ppd_address: string
  raw_address: string
  created_at: string
  updated_at: string
}

export type JobStatus =
  | 'pending'
  | 'converting'
  | 'submitted'
  | 'queued'
  | 'held'
  | 'paused'
  | 'printing'
  | 'completed'
  | 'failed'
  | 'cancelled'

export interface Job {
  id: number
  printer_id: number
  printer_name: string
  source: 'web' | 'local' | 'test' | 'maintenance'
  filename: string
  source_ip: string
  cups_user: string
  pages: number
  page_range: string
  page_parity?: 'all' | 'odd' | 'even'
  output_order?: 'normal' | 'reverse'
  duplex: string
  copies: number
  paper_size: string
  orientation: string
  color_mode: string
  scaling: string
  print_mode?: 'document' | 'idcard' | 'invoice' | 'photos' | 'booklet' | 'longimage' | 'maintenance'
  status: JobStatus
  cups_job_id: string
  error_message: string
  preview_path?: string
  created_at: string
  updated_at: string
}

export interface Driver {
  id: number
  name: string
  version: string
  kind: 'builtin' | 'package' | 'ppd'
  source: string
  state: 'ready' | 'degraded' | 'missing'
  models_count: number
  license: string
  installed_at: string
  updated_at: string
}

export interface Model {
  name: string
  description: string
  driver: string
  brand: string
}

export interface PPDOption {
  keyword: string
  text: string
  default: string
  choices: string[]
}

export interface LayoutSlot {
  page: number
  col: number
  row: number
  rotate: number
}

export interface LayoutSheet {
  index: number
  slots: LayoutSlot[]
}

export interface LayoutGeometry {
  cols: number
  rows: number
  paper_width: number
  paper_height: number
  margin_left: number
  margin_top: number
  margin_right: number
  margin_bottom: number
  page_width: number
  page_height: number
  pages_per_sheet: number
  border: boolean
  reverse: boolean
  flip_horizontal: boolean
  sheets: LayoutSheet[]
}

export interface PaperArea {
  page_size: string
  width: number
  height: number
  left: number
  bottom: number
  right: number
  top: number
}

export interface Overview {
  cups: {
    version: string
    state: string
    server_name: string
    ports: number[]
    web_interface: boolean
    share_printers: boolean
  }
  printers: number
  active_jobs: number
  completed_jobs_today: number
  default_printer: string
}

export interface Device {
  id: number
  kind: string
  name: string
  model: string
  brand: string
  device_uri: string
  ip: string
  source: string
  metadata: string
  last_seen: string
}

export interface ApiError {
  error: { code: string; message: string }
}

export interface Scanner {
  name: string
  uri: string
}

export interface ScanDiagnosis {
  scanimage_ok: boolean
  scanimage_output: string
  sane_find_scanner: string
  backends: string[]
  usb_devices: string[]
  packages: Record<string, string>
  scanners: Scanner[]
  advice: string
}

export interface ScanJob {
  id: number
  scanner: string
  filename: string
  format: string
  resolution: number
  color_mode: string
  status: string
  created_at: string
  updated_at: string
}

export interface SharingPrinter {
  id: number
  name: string
  model: string
  state: string
  is_default: boolean
  is_shared: boolean
  allow_discovery: boolean
  airprint_enabled: boolean
  device_uri: string
  ppd_queue: string
  raw_queue: string
  ipp_user?: string
  ppd_uri: string
  raw_uri: string
  web_url: string
}

export interface SharingInfo {
  direct_web_url?: string
  auth_mode?: 'token' | 'fnos'
  deploy_mode?: 'token' | 'fnos'
  public_host: string
  cups_port: string
  web_port: string
  printers: SharingPrinter[]
}

export interface MaintenanceAction {
  id: string
  label: string
  description: string
  timeout: number
  confirm: boolean
}

export interface MaintenanceCapabilities {
  driver: string
  status: 'ready' | 'none' | 'parsing'
  message?: string
  actions: MaintenanceAction[] | null
}

export interface AuthConfig {
  mode: 'token' | 'fnos'
  token_login: boolean
  auth_required: boolean
  base_path: string
  capabilities: { nas_picker: boolean }
}
