export type RepresentationState =
  | 'pending'
  | 'verifying'
  | 'active'
  | 'superseded'
  | 'retired'
  | 'failed'

export type JobState =
  | 'pending'
  | 'running'
  | 'completed'
  | 'skipped'
  | 'failed'
  | 'cancelled'

export interface LogicalObject {
  id: string
  logical_key: string
  original_filename: string
  content_type: string
  detected_format: string
  detected_category: string
  generation: number
  active_representation_id: string
  created_at: string
  updated_at: string
}

export interface Representation {
  representation_id: string
  logical_object_id: string
  engine: string
  codec: string
  codec_version: string
  encoder_parameters?: Record<string, string>
  original_size: number
  stored_size: number
  original_sha256: string
  stored_sha256: string
  reconstructed_sha256: string
  state: RepresentationState
  physical_object_key: string
  manifest_key?: string
  created_at: string
}

export interface OptimizationJob {
  job_id: string
  logical_object_id: string
  job_state: JobState
  priority: number
  requested_level?: string
  attempt_count: number
  max_attempts: number
  lease_owner?: string
  fencing_token: number
  decision_json?: string
  error_details?: string
  created_at: string
  updated_at: string
}

export interface ControllerDecision {
  action: 'compress' | 'passthrough'
  outcome?: string
  engine: string
  algorithm: string
  level?: string
  priority: number
  max_trials?: number
  estimated_savings_pct: number
  estimated_saved_bytes: number
  reason: string
}

export interface ObjectSummary {
  logical_object: LogicalObject
  active_representation: Representation | null
  optimization_job?: OptimizationJob | null
}

export interface ObjectDetail {
  logical_object: LogicalObject
  active_representation: Representation | null
  representations: Representation[]
}

export interface OptimizationResult {
  object_summary: ObjectSummary
  activated: boolean
  reason: string
  candidate_size?: number
  saved_bytes?: number
}

export interface ResourceSnapshot {
  num_cpu: number
  heap_alloc_bytes: number
  max_concurrent_jobs: number
  active_jobs: number
  pending_jobs: number
  global_memory_budget_bytes: number
  reserved_memory_bytes: number
  available_memory_bytes: number
  memory_pressure: 'low' | 'moderate' | 'high'
}

export interface FormatMetric {
  format: string
  object_count: number
  original_bytes: number
  stored_bytes: number
  saved_bytes: number
  ratio: number
}

export interface BenchmarkMetrics {
  logical_object_count: number
  total_original_bytes: number
  total_active_stored_bytes: number
  total_bytes_saved: number
  compression_ratio: number
  space_savings_pct: number
  completed_jobs: number
  skipped_jobs: number
  failed_jobs: number
  cancelled_jobs: number
  active_representations: number
  retired_representations: number
  format_breakdown?: FormatMetric[]
}

export interface JournalEntry {
  seq: number
  op_id: string
  op_type: string
  logical_object_id: string
  representation_id?: string
  generation: number
  physical_object_key?: string
  details_json?: string
  committed_at: string
}

export interface SystemGCStats {
  pending_deletions: number
  active_read_leases: number
}

export interface BatchUploadItem {
  name: string
  size: number
  status: 'queued' | 'uploading' | 'compressed' | 'identity' | 'error'
  engine?: string
  codec?: string
  storedSize?: number
  message?: string
}
