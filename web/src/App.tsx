import { useCallback, useEffect, useMemo, useState } from 'react'
import { Icon } from './components/Icon'
import {
  BatchUploadItem,
  BenchmarkMetrics,
  ControllerDecision,
  JournalEntry,
  ObjectDetail,
  ObjectSummary,
  OptimizationJob,
  OptimizationResult,
  ResourceSnapshot,
  SystemGCStats,
} from './types'

type NavView = 'home' | 'files' | 'compressor' | 'analytics'
type FolderFilter = 'all' | 'Optimized' | 'Original' | 'Processing' | 'Failed'
type CompressorStage = 'initial' | 'selected' | 'processing' | 'completed' | 'no-savings' | 'error' | 'batch'

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  const k = 1024
  const units = ['B', 'KiB', 'MiB', 'GiB']
  const idx = Math.min(Math.floor(Math.log(bytes) / Math.log(k)), units.length - 1)
  return `${(bytes / Math.pow(k, idx)).toFixed(idx === 0 ? 0 : 2)} ${units[idx]}`
}

function calcSavingsPct(orig: number, stored: number): number {
  if (!orig || orig <= 0) return 0
  return ((orig - stored) / orig) * 100
}

function parseDecision(raw?: string): ControllerDecision | null {
  if (!raw) return null
  try {
    return JSON.parse(raw) as ControllerDecision
  } catch {
    return null
  }
}

function deriveStatus(item: ObjectSummary, job?: OptimizationJob): FolderFilter {
  const rep = item.active_representation
  if (job?.job_state === 'pending' || job?.job_state === 'running') {
    return 'Processing'
  }
  if (job?.job_state === 'failed') {
    return 'Failed'
  }
  if (rep && rep.engine !== 'identity' && rep.stored_size < rep.original_size) {
    return 'Optimized'
  }
  return 'Original'
}

function StatusPill({ status, rep }: { status: FolderFilter; rep: ObjectSummary['active_representation'] }) {
  if (status === 'Optimized' && rep) {
    return (
      <span className="tag-pill tag-success">
        {rep.engine}/{rep.codec}
      </span>
    )
  }
  if (status === 'Processing') {
    return <span className="tag-pill tag-blue">Processing</span>
  }
  if (status === 'Failed') {
    return <span className="tag-pill tag-error">Failed</span>
  }
  return <span className="tag-pill tag-warn">Identity (Original)</span>
}

export default function App() {
  const [view, setView] = useState<NavView>('home')
  const [navCollapsed, setNavCollapsed] = useState(false)
  const [mobileNavOpen, setMobileNavOpen] = useState(false)

  const [objects, setObjects] = useState<ObjectSummary[]>([])
  const [jobs, setJobs] = useState<OptimizationJob[]>([])
  const [resources, setResources] = useState<ResourceSnapshot | null>(null)
  const [metrics, setMetrics] = useState<BenchmarkMetrics | null>(null)
  const [health, setHealth] = useState<'checking' | 'ok' | 'error'>('checking')

  // Search, filter, sort & inspector selection
  const [globalSearch, setGlobalSearch] = useState('')
  const [folderFilter, setFolderFilter] = useState<FolderFilter>('all')
  const [sortOrder, setSortOrder] = useState<'date-desc' | 'name-asc' | 'orig-desc' | 'saved-desc'>('date-desc')
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [selectedDetail, setSelectedDetail] = useState<ObjectDetail | null>(null)
  const [filesNotice, setFilesNotice] = useState<{ type: 'success' | 'error'; text: string } | null>(null)
  const [optimizingId, setOptimizingId] = useState<string | null>(null)

  // Compressor workflow state (matching 6 Stitch states)
  const [compStage, setCompStage] = useState<CompressorStage>('initial')
  const [pickedFile, setPickedFile] = useState<File | null>(null)
  const [logicalKeyInput, setLogicalKeyInput] = useState('')
  const [levelInput, setLevelInput] = useState('auto')
  const [dragging, setDragging] = useState(false)
  const [compErrorMsg, setCompErrorMsg] = useState('')
  const [compSummary, setCompSummary] = useState<ObjectSummary | null>(null)
  const [compJob, setCompJob] = useState<OptimizationJob | null>(null)
  const [batchItems, setBatchItems] = useState<BatchUploadItem[]>([])
  const [batchRunning, setBatchRunning] = useState(false)

  // Live Operation Journal, GC & dictionary controls (Analytics)
  const [journalEntries, setJournalEntries] = useState<JournalEntry[]>([])
  const [gcStats, setGcStats] = useState<SystemGCStats | null>(null)
  const [sysNotice, setSysNotice] = useState<{ type: 'success' | 'error'; text: string } | null>(null)
  const [gcRunning, setGcRunning] = useState(false)
  const [dictTraining, setDictTraining] = useState(false)

  const refreshAll = useCallback(async () => {
    try {
      const [objResp, jobsResp, resResp, benchResp, jResp] = await Promise.all([
        fetch('/api/v1/objects'),
        fetch('/api/v1/jobs?limit=100'),
        fetch('/api/v1/system/resources'),
        fetch('/api/v1/metrics/benchmark'),
        fetch('/api/v1/system/journal?limit=25'),
      ])
      if (objResp.ok) {
        const d = await objResp.json()
        setObjects(d.objects ?? [])
      }
      if (jobsResp.ok) {
        const d = await jobsResp.json()
        setJobs(d.jobs ?? [])
      }
      if (resResp.ok) {
        setResources((await resResp.json()) as ResourceSnapshot)
      }
      if (benchResp.ok) {
        setMetrics((await benchResp.json()) as BenchmarkMetrics)
      }
      if (jResp.ok) {
        const jd = await jResp.json()
        setJournalEntries(jd.entries ?? [])
        setGcStats(jd.gc ?? null)
      }
    } catch (err) {
      console.error('Failed refreshing IRIS state:', err)
    }
  }, [])

  const checkHealth = useCallback(async () => {
    try {
      const r = await fetch('/healthz')
      setHealth(r.ok ? 'ok' : 'error')
    } catch {
      setHealth('error')
    }
  }, [])

  const loadObjectDetail = useCallback(async (id: string) => {
    try {
      const r = await fetch(`/api/v1/objects/${encodeURIComponent(id)}/metadata`)
      if (r.ok) {
        const detail = (await r.json()) as ObjectDetail
        setSelectedDetail(detail)
      }
    } catch (err) {
      console.error('Metadata load error:', err)
    }
  }, [])

  useEffect(() => {
    void checkHealth()
    void refreshAll()
  }, [checkHealth, refreshAll])

  // Auto-poll while background jobs are pending or running
  useEffect(() => {
    const busy = jobs.some((j) => j.job_state === 'pending' || j.job_state === 'running')
    if (!busy && compStage !== 'processing') return
    const timer = window.setInterval(() => {
      void refreshAll()
    }, 600)
    return () => window.clearInterval(timer)
  }, [jobs, compStage, refreshAll])

  // Refresh selected object detail automatically if its state changes
  useEffect(() => {
    if (selectedId) {
      void loadObjectDetail(selectedId)
    } else {
      setSelectedDetail(null)
    }
  }, [selectedId, objects, loadObjectDetail])

  // Latest job lookup per object
  const latestJobByObject = useMemo(() => {
    const map = new Map<string, OptimizationJob>()
    for (const j of jobs) {
      if (!map.has(j.logical_object_id)) {
        map.set(j.logical_object_id, j)
      }
    }
    return map
  }, [jobs])

  // Live totals across active representations
  const totals = useMemo(() => {
    let orig = 0
    let stored = 0
    let optCount = 0
    let origOnlyCount = 0
    let procCount = 0
    let failCount = 0
    let optOrigBytes = 0
    let origOnlyBytes = 0

    for (const item of objects) {
      const rep = item.active_representation
      const o = rep?.original_size ?? 0
      const s = rep?.stored_size ?? 0
      orig += o
      stored += s

      const st = deriveStatus(item, latestJobByObject.get(item.logical_object.id))
      if (st === 'Optimized') {
        optCount++
        optOrigBytes += s
      } else if (st === 'Processing') {
        procCount++
      } else if (st === 'Failed') {
        failCount++
      } else {
        origOnlyCount++
        origOnlyBytes += o
      }
    }

    return {
      count: objects.length,
      orig,
      stored,
      saved: orig - stored,
      pct: calcSavingsPct(orig, stored),
      ratio: orig > 0 ? stored / orig : 1,
      optCount,
      origOnlyCount,
      procCount,
      failCount,
      optOrigBytes,
      origOnlyBytes,
    }
  }, [objects, latestJobByObject])

  // Filtered + sorted Files list
  const visibleFiles = useMemo(() => {
    const q = globalSearch.trim().toLowerCase()
    const list = objects.filter((item) => {
      const st = deriveStatus(item, latestJobByObject.get(item.logical_object.id))
      if (folderFilter !== 'all' && st !== folderFilter) return false
      if (q) {
        const hay = `${item.logical_object.original_filename} ${item.logical_object.logical_key} ${item.logical_object.detected_format}`.toLowerCase()
        if (!hay.includes(q)) return false
      }
      return true
    })

    list.sort((a, b) => {
      const ra = a.active_representation
      const rb = b.active_representation
      if (sortOrder === 'name-asc') {
        return a.logical_object.original_filename.localeCompare(b.logical_object.original_filename)
      }
      if (sortOrder === 'orig-desc') {
        return (rb?.original_size ?? 0) - (ra?.original_size ?? 0)
      }
      if (sortOrder === 'saved-desc') {
        const sa = (ra?.original_size ?? 0) - (ra?.stored_size ?? 0)
        const sb = (rb?.original_size ?? 0) - (rb?.stored_size ?? 0)
        return sb - sa
      }
      return new Date(b.logical_object.created_at).getTime() - new Date(a.logical_object.created_at).getTime()
    })
    return list
  }, [objects, latestJobByObject, folderFilter, globalSearch, sortOrder])

  // Live poll specific uploaded job in Compressor view
  useEffect(() => {
    if (compStage !== 'processing' || !compSummary) return
    const jobID = compSummary.optimization_job?.job_id
    if (!jobID) {
      // Sync or none mode
      const rep = compSummary.active_representation
      if (rep && rep.stored_size < rep.original_size) {
        setCompStage('completed')
      } else {
        setCompStage('no-savings')
      }
      return
    }

    let cancelled = false
    const timer = window.setInterval(async () => {
      if (cancelled) return
      try {
        const jr = await fetch(`/api/v1/jobs/${encodeURIComponent(jobID)}`)
        if (!jr.ok) return
        const job = (await jr.json()) as OptimizationJob
        setCompJob(job)

        if (job.job_state === 'completed' || job.job_state === 'skipped' || job.job_state === 'failed' || job.job_state === 'cancelled') {
          const mr = await fetch(`/api/v1/objects/${encodeURIComponent(compSummary.logical_object.id)}/metadata`)
          if (mr.ok) {
            const detail = (await mr.json()) as ObjectDetail
            setCompSummary({
              logical_object: detail.logical_object,
              active_representation: detail.active_representation,
              optimization_job: job,
            })
            const rep = detail.active_representation
            if (job.job_state === 'failed') {
              setCompErrorMsg(job.error_details || 'Optimization job failed; original identity bytes remain intact.')
              setCompStage('error')
            } else if (rep && rep.engine !== 'identity' && rep.stored_size < rep.original_size) {
              setCompStage('completed')
            } else {
              setCompStage('no-savings')
            }
          }
          await refreshAll()
        }
      } catch (err) {
        console.error('Job poll error:', err)
      }
    }, 350)

    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [compStage, compSummary, refreshAll])

  function handleSelectFile(file: File | null) {
    if (!file) return
    setPickedFile(file)
    setCompErrorMsg('')
    if (file.size === 0) {
      setCompErrorMsg('Empty 0-byte files cannot gain compression savings. Please choose a non-empty file.')
      setCompStage('error')
      return
    }
    setCompStage('selected')
  }

  async function handleSelectFiles(fileList: FileList | null) {
    if (!fileList || fileList.length === 0) return
    if (fileList.length === 1) {
      handleSelectFile(fileList[0])
      return
    }
    const files = Array.from(fileList)
    const initial: BatchUploadItem[] = files.map((f) => ({
      name: f.name,
      size: f.size,
      status: f.size === 0 ? 'error' : 'queued',
      message: f.size === 0 ? 'Empty 0-byte file skipped' : 'Waiting in queue',
    }))
    setBatchItems(initial)
    setBatchRunning(true)
    setCompStage('batch')

    for (let i = 0; i < files.length; i++) {
      const f = files[i]
      if (f.size === 0) continue
      setBatchItems((prev) =>
        prev.map((it, idx) => (idx === i ? { ...it, status: 'uploading', message: 'Streaming & verifying SHA-256...' } : it)),
      )
      try {
        const form = new FormData()
        form.append('level', levelInput)
        form.append('mode', 'sync')
        form.append('file', f)
        const resp = await fetch('/api/v1/objects', { method: 'POST', body: form })
        const body = await resp.json()
        if (!resp.ok) {
          throw new Error(body.error || `HTTP ${resp.status}`)
        }
        const summary = body as ObjectSummary
        const rep = summary.active_representation
        const compressed = Boolean(rep && rep.engine !== 'identity' && rep.stored_size < rep.original_size)
        setBatchItems((prev) =>
          prev.map((it, idx) =>
            idx === i
              ? {
                  ...it,
                  status: compressed ? 'compressed' : 'identity',
                  engine: rep?.engine ?? 'identity',
                  codec: rep?.codec ?? 'none',
                  storedSize: rep?.stored_size ?? f.size,
                  message: compressed
                    ? `Saved ${formatBytes(f.size - (rep?.stored_size ?? f.size))}`
                    : 'Retained exact identity',
                }
              : it,
          ),
        )
      } catch (err) {
        setBatchItems((prev) =>
          prev.map((it, idx) =>
            idx === i
              ? { ...it, status: 'error', message: err instanceof Error ? err.message : 'Upload failed' }
              : it,
          ),
        )
      }
    }
    setBatchRunning(false)
    await refreshAll()
  }

  async function handleRunSafeGC() {
    setGcRunning(true)
    setSysNotice(null)
    try {
      const r = await fetch('/api/v1/system/gc', { method: 'POST' })
      const body = await r.json()
      if (!r.ok) {
        throw new Error(body.error || `GC failed (HTTP ${r.status})`)
      }
      setSysNotice({
        type: 'success',
        text: `Safe GC complete: retired ${body.retired_count ?? 0} superseded entries and deleted ${body.deleted_count ?? 0} unleased blobs.`,
      })
      await refreshAll()
    } catch (err) {
      setSysNotice({ type: 'error', text: err instanceof Error ? err.message : 'GC failed' })
    } finally {
      setGcRunning(false)
    }
  }

  async function handleTrainJsonDict() {
    setDictTraining(true)
    setSysNotice(null)
    try {
      const r = await fetch('/api/v1/dictionaries/train?format=json&min_samples=3', { method: 'POST' })
      const body = await r.json()
      if (!r.ok) {
        throw new Error(body.error || `Dictionary training failed (HTTP ${r.status})`)
      }
      setSysNotice({
        type: 'success',
        text: `Trained & registered immutable Zstd dictionary ${body.id} (${body.format}, ${formatBytes(body.size_bytes)}).`,
      })
      await refreshAll()
    } catch (err) {
      setSysNotice({ type: 'error', text: err instanceof Error ? err.message : 'Dictionary training failed' })
    } finally {
      setDictTraining(false)
    }
  }

  async function handleStartCompress() {
    if (!pickedFile) return
    setCompErrorMsg('')
    setCompJob(null)
    setCompStage('processing')

    try {
      const form = new FormData()
      if (logicalKeyInput.trim()) {
        form.append('logical_key', logicalKeyInput.trim())
      }
      form.append('level', levelInput)
      form.append('file', pickedFile)

      const resp = await fetch('/api/v1/objects', { method: 'POST', body: form })
      const body = await resp.json()
      if (!resp.ok) {
        throw new Error(body.error || `Upload failed (HTTP ${resp.status})`)
      }

      const summary = body as ObjectSummary
      setCompSummary(summary)
      setSelectedId(summary.logical_object.id)
      await refreshAll()

      if (!summary.optimization_job) {
        const rep = summary.active_representation
        if (rep && rep.engine !== 'identity' && rep.stored_size < rep.original_size) {
          setCompStage('completed')
        } else {
          setCompStage('no-savings')
        }
      }
    } catch (err) {
      setCompErrorMsg(err instanceof Error ? err.message : 'Upload failed')
      setCompStage('error')
    }
  }

  async function handleOptimizeNow(objectID: string, lvl = 'auto') {
    setOptimizingId(objectID)
    setFilesNotice(null)
    try {
      const r = await fetch(`/api/v1/objects/${encodeURIComponent(objectID)}/optimize?level=${encodeURIComponent(lvl)}`, {
        method: 'POST',
      })
      const body = await r.json()
      if (!r.ok) {
        throw new Error(body.error || `Optimize failed (HTTP ${r.status})`)
      }
      const res = body as OptimizationResult
      setFilesNotice({
        type: 'success',
        text: res.activated
          ? `Optimized! Saved ${formatBytes(res.saved_bytes ?? 0)}. ${res.reason}`
          : `Retained identity safely: ${res.reason}`,
      })
      await refreshAll()
      if (selectedId === objectID) {
        await loadObjectDetail(objectID)
      }
    } catch (err) {
      setFilesNotice({ type: 'error', text: err instanceof Error ? err.message : 'Optimization error' })
    } finally {
      setOptimizingId(null)
    }
  }

  async function handleDeleteObject(objectID: string, filename: string) {
    setFilesNotice(null)
    try {
      const r = await fetch(`/api/v1/objects/${encodeURIComponent(objectID)}`, { method: 'DELETE' })
      const body = await r.json()
      if (!r.ok) {
        throw new Error(body.error || `Delete failed (HTTP ${r.status})`)
      }
      setFilesNotice({ type: 'success', text: `Deleted "${filename}" and cleaned up unused storage representations.` })
      if (selectedId === objectID) {
        setSelectedId(null)
        setSelectedDetail(null)
      }
      await refreshAll()
    } catch (err) {
      setFilesNotice({ type: 'error', text: err instanceof Error ? err.message : 'Delete failed' })
    }
  }

  function triggerDownload(objectID: string, filename: string) {
    const a = document.createElement('a')
    a.href = `/api/v1/objects/${encodeURIComponent(objectID)}`
    a.download = filename
    document.body.appendChild(a)
    a.click()
    a.remove()
    setFilesNotice({
      type: 'success',
      text: `Retrieved active representation for "${filename}", decoded, and verified original SHA-256 bytes.`,
    })
  }

  const selectedDecision = useMemo(() => {
    if (!selectedId) return null
    return parseDecision(latestJobByObject.get(selectedId)?.decision_json)
  }, [selectedId, latestJobByObject])

  const compDecision = useMemo(() => parseDecision(compJob?.decision_json), [compJob])

  return (
    <div className="app-shell">
      {/* Fluent 2 Top Application Bar */}
      <header className="topbar">
        <div className="topbar-left">
          <button
            type="button"
            className="icon-btn-header"
            aria-label="Toggle navigation"
            onClick={() => {
              if (window.innerWidth <= 720) {
                setMobileNavOpen((v) => !v)
              } else {
                setNavCollapsed((v) => !v)
              }
            }}
          >
            <Icon name="menu" size={18} />
          </button>
          <button type="button" className="brand-btn" onClick={() => setView('home')}>
            <Icon name="compress" size={18} />
            <span>IRIS</span>
          </button>
        </div>

        <form
          className="topbar-search"
          onSubmit={(e) => {
            e.preventDefault()
            setView('files')
          }}
        >
          <span className="topbar-search-icon">
            <Icon name="search" size={15} />
          </span>
          <input
            type="search"
            aria-label="Search stored files"
            placeholder="Search stored files by name, key, or format..."
            value={globalSearch}
            onChange={(e) => {
              setGlobalSearch(e.target.value)
              if (view !== 'files' && e.target.value.trim().length > 0) {
                setView('files')
              }
            }}
          />
        </form>

        <div className="topbar-right">
          <div className="health-badge" title="Live connection to Go Gateway + SQLite catalog">
            <span className={`health-dot ${health}`} />
            <span>{health === 'ok' ? 'Gateway & Store Healthy' : health === 'error' ? 'Backend Offline' : 'Connecting...'}</span>
          </div>
        </div>
      </header>

      <div className="workspace-body">
        {/* Persistent Left Navigation */}
        <aside className={`left-nav ${navCollapsed ? 'collapsed' : ''} ${mobileNavOpen ? 'mobile-open' : ''}`}>
          <nav className="nav-list">
            {(
              [
                { id: 'home', label: 'Home', icon: 'home' },
                { id: 'files', label: 'Files', icon: 'folder_open' },
                { id: 'compressor', label: 'Compressor', icon: 'upload_file' },
                { id: 'analytics', label: 'Analytics', icon: 'analytics' },
              ] as const
            ).map((item) => (
              <button
                key={item.id}
                type="button"
                className={`nav-item ${view === item.id ? 'active' : ''}`}
                onClick={() => {
                  setView(item.id)
                  setMobileNavOpen(false)
                }}
              >
                <Icon name={item.icon} size={18} />
                {!navCollapsed && <span>{item.label}</span>}
              </button>
            ))}
          </nav>

          {!navCollapsed && (
            <div className="nav-footer">
              <span className="nav-footer-title">IRIS Middleware (M13)</span>
              <span className="nav-footer-sub">
                {resources
                  ? `${resources.active_jobs}/${resources.max_concurrent_jobs} workers · ${resources.memory_pressure} load`
                  : 'SQLite WAL · ObjectStore'}
              </span>
            </div>
          )}
        </aside>

        <main className="main-area">
          {/* VIEW 1: HOME */}
          {view === 'home' && (
            <div className="page-wrap">
              <div>
                <div className="breadcrumb">
                  <span>IRIS</span>
                  <span>/</span>
                  <span>Home</span>
                </div>
                <h1 className="page-title">Workspace overview</h1>
                <p className="page-desc">
                  Original-first storage with independent Text, Image, Video (V1 &amp; V2), and Shared Generic engines verified by SHA-256.
                </p>
              </div>

              <div className="command-bar">
                <div className="btn-group">
                  <button
                    type="button"
                    className="btn btn-primary"
                    onClick={() => {
                      setCompStage('initial')
                      setView('compressor')
                    }}
                  >
                    <Icon name="upload_file" size={16} />
                    <span>Upload file</span>
                  </button>
                  <button type="button" className="btn" onClick={() => setView('files')}>
                    <Icon name="folder_open" size={16} />
                    <span>Open Files</span>
                  </button>
                  <button type="button" className="btn" onClick={() => setView('analytics')}>
                    <Icon name="analytics" size={16} />
                    <span>Analytics</span>
                  </button>
                </div>
                <span className="mono tag-pill tag-blue">Byte-exact SHA-256 verified</span>
              </div>

              <section className="card">
                <div className="card-header-row">
                  <h2 className="card-title">Live storage overview</h2>
                  <span className="mono stat-sub">
                    {totals.pct > 0 ? `${totals.pct.toFixed(1)}% net reduction` : 'Original bytes protected'}
                  </span>
                </div>
                <div className="summary-strip">
                  <div className="summary-cell">
                    <span className="stat-label">Original data uploaded</span>
                    <span className="stat-value tabular-nums">{formatBytes(totals.orig)}</span>
                    <span className="stat-sub">Logical bytes submitted</span>
                  </div>
                  <div className="summary-cell">
                    <span className="stat-label">Physical storage used</span>
                    <span className="stat-value tabular-nums">{formatBytes(totals.stored)}</span>
                    <span className="stat-sub">Active stored representations</span>
                  </div>
                  <div className="summary-cell">
                    <span className="stat-label">Stored logical files</span>
                    <span className="stat-value tabular-nums">{totals.count}</span>
                    <span className="stat-sub">
                      {totals.optCount} optimized · {totals.origOnlyCount} identity
                    </span>
                  </div>
                </div>
              </section>

              <section style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                  <h2 style={{ margin: 0, fontSize: '18px', fontWeight: 600 }}>Recent file activity</h2>
                  <button type="button" className="btn btn-sm" onClick={() => setView('files')}>
                    View all in Files
                  </button>
                </div>

                <div className="table-wrap">
                  <table className="fluent-table">
                    <thead>
                      <tr>
                        <th>File name</th>
                        <th className="text-right">Original size</th>
                        <th className="text-right">Stored size</th>
                        <th>Status / Engine</th>
                        <th className="text-right">Saved</th>
                      </tr>
                    </thead>
                    <tbody>
                      {objects.length === 0 ? (
                        <tr>
                          <td colSpan={5} style={{ textAlign: 'center', padding: '32px' }}>
                            <div style={{ color: 'var(--text-variant)', marginBottom: '8px' }}>
                              No files uploaded yet.
                            </div>
                            <button type="button" className="btn btn-primary btn-sm" onClick={() => setView('compressor')}>
                              Upload a file in Compressor
                            </button>
                          </td>
                        </tr>
                      ) : (
                        objects.slice(0, 8).map((item) => {
                          const obj = item.logical_object
                          const rep = item.active_representation
                          const o = rep?.original_size ?? 0
                          const s = rep?.stored_size ?? 0
                          const pct = calcSavingsPct(o, s)
                          const st = deriveStatus(item, latestJobByObject.get(obj.id))
                          return (
                            <tr
                              key={obj.id}
                              style={{ cursor: 'pointer' }}
                              onClick={() => {
                                setSelectedId(obj.id)
                                setView('files')
                              }}
                            >
                              <td>
                                <span className="mono" style={{ fontWeight: 600 }}>
                                  {obj.original_filename}
                                </span>
                                <div className="stat-sub">{obj.detected_format.toUpperCase()}</div>
                              </td>
                              <td className="text-right mono tabular-nums">{formatBytes(o)}</td>
                              <td className="text-right mono tabular-nums">{formatBytes(s)}</td>
                              <td>
                                <StatusPill status={st} rep={rep} />
                              </td>
                              <td className="text-right mono tabular-nums" style={{ color: pct > 0 ? 'var(--success)' : 'var(--text-variant)' }}>
                                {pct > 0 ? `${pct.toFixed(1)}%` : '0%'}
                              </td>
                            </tr>
                          )
                        })
                      )}
                    </tbody>
                  </table>
                </div>
              </section>
            </div>
          )}

          {/* VIEW 2: FILES (EXPLORER + INFO INSPECTOR) */}
          {view === 'files' && (
            <div className="explorer-grid">
              <section className="explorer-main">
                <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', justifyContent: 'space-between', gap: '8px' }}>
                  <div className="breadcrumb">
                    <button type="button" onClick={() => setView('home')} aria-label="Back to Home">
                      <Icon name="arrow_back" size={15} />
                    </button>
                    <Icon name="folder" size={15} />
                    <button type="button" onClick={() => setView('home')}>
                      IRIS
                    </button>
                    <span>/</span>
                    <strong style={{ color: 'var(--text)' }}>
                      {folderFilter === 'all' ? 'All files' : folderFilter}
                    </strong>
                  </div>

                  <div className="btn-group">
                    <button type="button" className="btn btn-sm" onClick={() => void refreshAll()}>
                      <Icon name="refresh" size={14} />
                      <span>Refresh</span>
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={!selectedDetail?.logical_object}
                      onClick={() => {
                        if (selectedDetail) {
                          triggerDownload(selectedDetail.logical_object.id, selectedDetail.logical_object.original_filename)
                        }
                      }}
                    >
                      <Icon name="download" size={14} />
                      <span>Download selected</span>
                    </button>
                  </div>
                </div>

                <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', justifyContent: 'space-between', gap: '12px' }}>
                  <h1 className="page-title" style={{ margin: 0 }}>
                    Storage explorer
                  </h1>
                  <button
                    type="button"
                    className="btn btn-dark"
                    onClick={() => {
                      setCompStage('initial')
                      setView('compressor')
                    }}
                  >
                    <Icon name="upload_file" size={16} />
                    <span>Upload file</span>
                  </button>
                </div>

                <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', justifyContent: 'space-between', gap: '10px' }}>
                  <div className="topbar-search" style={{ maxWidth: '340px' }}>
                    <span className="topbar-search-icon">
                      <Icon name="search" size={15} />
                    </span>
                    <input
                      type="search"
                      placeholder="Filter files..."
                      value={globalSearch}
                      onChange={(e) => setGlobalSearch(e.target.value)}
                    />
                  </div>

                  <div className="btn-group">
                    <label style={{ display: 'flex', alignItems: 'center', gap: '6px', fontSize: '12px', color: 'var(--text-variant)' }}>
                      <strong>Filter:</strong>
                      <select
                        className="select-inline"
                        value={folderFilter}
                        onChange={(e) => setFolderFilter(e.target.value as FolderFilter)}
                      >
                        <option value="all">All statuses</option>
                        <option value="Optimized">Optimized</option>
                        <option value="Original">Kept original</option>
                        <option value="Processing">Processing</option>
                        <option value="Failed">Failed</option>
                      </select>
                    </label>

                    <label style={{ display: 'flex', alignItems: 'center', gap: '6px', fontSize: '12px', color: 'var(--text-variant)' }}>
                      <strong>Sort:</strong>
                      <select
                        className="select-inline"
                        value={sortOrder}
                        onChange={(e) => setSortOrder(e.target.value as typeof sortOrder)}
                      >
                        <option value="date-desc">Newest</option>
                        <option value="name-asc">Name (A-Z)</option>
                        <option value="orig-desc">Original size</option>
                        <option value="saved-desc">Space saved</option>
                      </select>
                    </label>
                  </div>
                </div>

                {filesNotice && (
                  <div className={`alert ${filesNotice.type === 'success' ? 'alert-success' : 'alert-error'}`} role="status">
                    <Icon name={filesNotice.type === 'success' ? 'verified' : 'error'} size={18} />
                    <span>{filesNotice.text}</span>
                  </div>
                )}

                {/* 3x2 Folder Grid matching Stitch Explorer */}
                <div className="folder-grid">
                  <button
                    type="button"
                    className={`folder-card ${folderFilter === 'all' ? 'active' : ''}`}
                    onClick={() => setFolderFilter('all')}
                  >
                    <div className="folder-top">
                      <Icon name="folder_open" size={22} />
                      <span className="mono folder-muted">ACTIVE</span>
                    </div>
                    <div>
                      <div className="folder-title">All logical files</div>
                      <div className="folder-muted">{totals.count} files</div>
                    </div>
                    <span className="mono folder-muted tabular-nums">{formatBytes(totals.orig)}</span>
                  </button>

                  <button
                    type="button"
                    className={`folder-card ${folderFilter === 'Optimized' ? 'active' : ''}`}
                    onClick={() => setFolderFilter('Optimized')}
                  >
                    <div className="folder-top">
                      <Icon name="folder" size={22} />
                      <span className="mono folder-muted">COMPRESSED</span>
                    </div>
                    <div>
                      <div className="folder-title">Optimized storage</div>
                      <div className="folder-muted">{totals.optCount} files</div>
                    </div>
                    <span className="mono folder-muted tabular-nums">{formatBytes(totals.optOrigBytes)}</span>
                  </button>

                  <button
                    type="button"
                    className={`folder-card ${folderFilter === 'Original' ? 'active' : ''}`}
                    onClick={() => setFolderFilter('Original')}
                  >
                    <div className="folder-top">
                      <Icon name="folder" size={22} />
                      <span className="mono folder-muted">IDENTITY</span>
                    </div>
                    <div>
                      <div className="folder-title">Kept as original</div>
                      <div className="folder-muted">{totals.origOnlyCount} files</div>
                    </div>
                    <span className="mono folder-muted tabular-nums">{formatBytes(totals.origOnlyBytes)}</span>
                  </button>

                  <button
                    type="button"
                    className={`folder-card ${folderFilter === 'Processing' ? 'active' : ''}`}
                    onClick={() => setFolderFilter('Processing')}
                  >
                    <div className="folder-top">
                      <Icon name="folder" size={22} />
                      <span className="mono folder-muted">QUEUE</span>
                    </div>
                    <div>
                      <div className="folder-title">Background queue</div>
                      <div className="folder-muted">{totals.procCount} active</div>
                    </div>
                    <span className="mono folder-muted tabular-nums">
                      {resources ? `${resources.pending_jobs} pending` : '0 pending'}
                    </span>
                  </button>

                  <button
                    type="button"
                    className={`folder-card ${folderFilter === 'Failed' ? 'active' : ''}`}
                    onClick={() => setFolderFilter('Failed')}
                  >
                    <div className="folder-top">
                      <Icon name="folder" size={22} />
                      <span className="mono folder-muted">ERRORS</span>
                    </div>
                    <div>
                      <div className="folder-title">Failed jobs</div>
                      <div className="folder-muted">{totals.failCount} files</div>
                    </div>
                    <span className="mono folder-muted tabular-nums">{metrics?.failed_jobs ?? 0} total fails</span>
                  </button>

                  <button
                    type="button"
                    className="folder-card dashed-cta"
                    onClick={() => {
                      setCompStage('initial')
                      setView('compressor')
                    }}
                  >
                    <div className="folder-top">
                      <Icon name="create_new_folder" size={22} />
                      <span className="mono" style={{ color: 'var(--iris-blue-dark)' }}>
                        INGEST
                      </span>
                    </div>
                    <div>
                      <div className="folder-title">Upload new data</div>
                      <div className="folder-muted">Original-first pipeline</div>
                    </div>
                    <span style={{ fontSize: '12px', fontWeight: 600, color: 'var(--iris-blue)' }}>Open Compressor →</span>
                  </button>
                </div>

                {/* Files Data Table */}
                <div className="table-wrap">
                  <table className="fluent-table">
                    <thead>
                      <tr>
                        <th>Name &amp; Format</th>
                        <th className="text-right">Original</th>
                        <th className="text-right">Stored</th>
                        <th className="text-right">Saved</th>
                        <th>Status</th>
                        <th className="text-right">Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {visibleFiles.length === 0 ? (
                        <tr>
                          <td colSpan={6} style={{ textAlign: 'center', padding: '28px', color: 'var(--text-variant)' }}>
                            No matching objects in catalog.
                          </td>
                        </tr>
                      ) : (
                        visibleFiles.map((item) => {
                          const obj = item.logical_object
                          const rep = item.active_representation
                          const o = rep?.original_size ?? 0
                          const s = rep?.stored_size ?? 0
                          const pct = calcSavingsPct(o, s)
                          const st = deriveStatus(item, latestJobByObject.get(obj.id))
                          return (
                            <tr
                              key={obj.id}
                              className={selectedId === obj.id ? 'selected-row' : ''}
                              style={{ cursor: 'pointer' }}
                              onClick={() => setSelectedId(obj.id)}
                            >
                              <td>
                                <div className="mono" style={{ fontWeight: 600 }}>
                                  {obj.original_filename}
                                </div>
                                <div className="stat-sub">
                                  {obj.detected_format.toUpperCase()} · {obj.detected_category}
                                </div>
                              </td>
                              <td className="text-right mono tabular-nums">{formatBytes(o)}</td>
                              <td className="text-right mono tabular-nums">{formatBytes(s)}</td>
                              <td className="text-right mono tabular-nums" style={{ color: pct > 0 ? 'var(--success)' : 'var(--text-variant)' }}>
                                {pct > 0 ? `${pct.toFixed(1)}%` : '0%'}
                              </td>
                              <td>
                                <StatusPill status={st} rep={rep} />
                              </td>
                              <td className="text-right" onClick={(e) => e.stopPropagation()}>
                                <div className="btn-group" style={{ justifyContent: 'flex-end' }}>
                                  <button
                                    type="button"
                                    className="btn btn-sm"
                                    title="Download verified original bytes"
                                    onClick={() => triggerDownload(obj.id, obj.original_filename)}
                                  >
                                    <Icon name="download" size={14} />
                                  </button>
                                  <button
                                    type="button"
                                    className="btn btn-sm btn-danger"
                                    title="Delete object"
                                    onClick={() => void handleDeleteObject(obj.id, obj.original_filename)}
                                  >
                                    <Icon name="delete" size={14} />
                                  </button>
                                </div>
                              </td>
                            </tr>
                          )
                        })
                      )}
                    </tbody>
                  </table>
                </div>
              </section>

              {/* Right Info Inspector */}
              <aside className="explorer-inspector" aria-label="Info inspector">
                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', borderBottom: '1px solid var(--outline-variant)', paddingBottom: '10px' }}>
                  <h2 style={{ margin: 0, fontSize: '18px', fontWeight: 600 }}>Info</h2>
                  <span className="tag-pill">
                    {selectedDetail ? `Gen ${selectedDetail.logical_object.generation}` : 'Overview'}
                  </span>
                </div>

                {/* Aggregate / Selected Breakdown */}
                <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
                  <div style={{ background: 'var(--forest-white)', border: '1px solid var(--outline-variant)', borderRadius: '4px', padding: '12px 14px', display: 'flex', flexDirection: 'column', gap: '6px' }}>
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: '12px', color: 'var(--text-variant)' }}>
                      <span>Total logical size</span>
                      <Icon name="description" size={15} />
                    </div>
                    <strong className="tabular-nums" style={{ fontSize: '20px' }}>
                      {formatBytes(totals.orig)}
                    </strong>
                    <div className="progress-track">
                      <div className="progress-fill-blue" style={{ width: '100%' }} />
                    </div>
                  </div>

                  <div style={{ background: 'var(--forest-white)', border: '1px solid var(--outline-variant)', borderRadius: '4px', padding: '12px 14px', display: 'flex', flexDirection: 'column', gap: '6px' }}>
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: '12px', color: 'var(--text-variant)' }}>
                      <span>Physical stored size</span>
                      <Icon name="storage" size={15} />
                    </div>
                    <strong className="tabular-nums" style={{ fontSize: '20px' }}>
                      {formatBytes(totals.stored)}
                    </strong>
                    <div className="progress-track">
                      <div
                        className="progress-fill-green"
                        style={{ width: `${totals.orig > 0 ? Math.min(100, (totals.stored / totals.orig) * 100) : 0}%` }}
                      />
                    </div>
                  </div>
                </div>

                <div>
                  <h3 style={{ margin: '0 0 10px', fontSize: '15px', fontWeight: 600 }}>Properties</h3>
                  {!selectedDetail ? (
                    <p className="stat-sub">
                      Select any file row from the explorer table to inspect its SHA-256 verification digest, optimization decision reason, and representation history.
                    </p>
                  ) : (
                    <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
                      <dl className="prop-list">
                        <div className="prop-row">
                          <dt>File name</dt>
                          <dd>{selectedDetail.logical_object.original_filename}</dd>
                        </div>
                        <div className="prop-row">
                          <dt>Logical key</dt>
                          <dd>{selectedDetail.logical_object.logical_key}</dd>
                        </div>
                        <div className="prop-row">
                          <dt>Format / Category</dt>
                          <dd>
                            {selectedDetail.logical_object.detected_format} ({selectedDetail.logical_object.detected_category})
                          </dd>
                        </div>
                        <div className="prop-row">
                          <dt>Active representation</dt>
                          <dd>
                            {selectedDetail.active_representation
                              ? `${selectedDetail.active_representation.engine} / ${selectedDetail.active_representation.codec}`
                              : '—'}
                          </dd>
                        </div>
                        <div className="prop-row">
                          <dt>Original size</dt>
                          <dd>{selectedDetail.active_representation?.original_size.toLocaleString()} B</dd>
                        </div>
                        <div className="prop-row">
                          <dt>Stored size</dt>
                          <dd>{selectedDetail.active_representation?.stored_size.toLocaleString()} B</dd>
                        </div>
                        <div className="prop-row">
                          <dt>Original SHA-256</dt>
                          <dd>{selectedDetail.active_representation?.original_sha256.slice(0, 16)}…</dd>
                        </div>
                        <div className="prop-row">
                          <dt>Reconstructed SHA-256</dt>
                          <dd style={{ color: 'var(--success)' }}>
                            {selectedDetail.active_representation?.reconstructed_sha256.slice(0, 16)}…
                          </dd>
                        </div>
                      </dl>

                      {selectedDecision && (
                        <div className="sub-tile">
                          <span className="stat-label">Controller Decision ({selectedDecision.outcome || selectedDecision.action})</span>
                          <span style={{ fontSize: '12px', color: 'var(--text)' }}>{selectedDecision.reason}</span>
                        </div>
                      )}

                      <div className="btn-group">
                        <span className="tag-pill tag-blue">Original-first</span>
                        <span className="tag-pill tag-success">SHA-256 Exact</span>
                      </div>

                      <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                        <button
                          type="button"
                          className="btn btn-primary"
                          onClick={() =>
                            triggerDownload(selectedDetail.logical_object.id, selectedDetail.logical_object.original_filename)
                          }
                        >
                          <Icon name="download" size={16} />
                          <span>Download Verified Original</span>
                        </button>

                        <button
                          type="button"
                          className="btn"
                          disabled={optimizingId === selectedDetail.logical_object.id}
                          onClick={() => void handleOptimizeNow(selectedDetail.logical_object.id, 'auto')}
                        >
                          <Icon name="bolt" size={16} />
                          <span>{optimizingId === selectedDetail.logical_object.id ? 'Optimizing...' : 'Re-run Optimization'}</span>
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              </aside>
            </div>
          )}

          {/* VIEW 3: COMPRESSOR */}
          {view === 'compressor' && (
            <div className="page-wrap">
              <div>
                <div className="breadcrumb">
                  <button type="button" onClick={() => setView('home')}>
                    IRIS
                  </button>
                  <span>/</span>
                  <span>Compressor</span>
                </div>
                <h1 className="page-title">Upload &amp; storage optimization</h1>
                <p className="page-desc">
                  IRIS commits your exact original bytes first, samples compressibility safely in the background, and only activates a smaller verified representation.
                </p>
              </div>

              <div className="command-bar">
                <button type="button" className="btn" onClick={() => setView('files')}>
                  <Icon name="folder_open" size={16} />
                  <span>View stored files</span>
                </button>
                <div className="btn-group">
                  <span className="stat-label">Mode:</span>
                  <span className="tag-pill">Original-first</span>
                  <span className="tag-pill tag-success">Byte-exact Lossless</span>
                </div>
              </div>

              {/* Optional Upload Policy Controls */}
              {(compStage === 'initial' || compStage === 'selected') && (
                <div className="card" style={{ padding: '14px 20px' }}>
                  <div className="field-row">
                    <div className="field">
                      <label htmlFor="logical-key-in">Logical Key (optional namespace path)</label>
                      <input
                        id="logical-key-in"
                        type="text"
                        placeholder="auto-generated UUID key if blank"
                        value={logicalKeyInput}
                        onChange={(e) => setLogicalKeyInput(e.target.value)}
                      />
                    </div>
                    <div className="field">
                      <label htmlFor="opt-level-in">Optimization Policy / Zstd Level</label>
                      <select id="opt-level-in" value={levelInput} onChange={(e) => setLevelInput(e.target.value)}>
                        <option value="auto">auto (Adaptive Controller — Recommended)</option>
                        <option value="fast">fast (low CPU overhead)</option>
                        <option value="default">default (balanced)</option>
                        <option value="better">better (higher ratio)</option>
                        <option value="best">best (max Zstd savings)</option>
                        <option value="none">none (store identity only)</option>
                      </select>
                    </div>
                  </div>
                </div>
              )}

              {/* STATE 1: Initial Drag-and-Drop */}
              {compStage === 'initial' && (
                <div className="card">
                  <div
                    className={`dropzone ${dragging ? 'dragging' : ''}`}
                    onDragOver={(e) => {
                      e.preventDefault()
                      setDragging(true)
                    }}
                    onDragLeave={() => setDragging(false)}
                    onDrop={(e) => {
                      e.preventDefault()
                      setDragging(false)
                      if (e.dataTransfer.files?.length) {
                        void handleSelectFiles(e.dataTransfer.files)
                      }
                    }}
                  >
                    <div className="dropzone-icon-box">
                      <Icon name="cloud_upload" size={22} />
                    </div>
                    <div style={{ maxWidth: '500px' }}>
                      <h2 style={{ margin: '0 0 4px', fontSize: '16px', fontWeight: 600 }}>
                        Drag and drop file(s), or browse
                      </h2>
                      <p className="stat-sub" style={{ margin: 0 }}>
                        Supports single or batch uploads across Text (JSON, CSV, LOG, XML, TXT), Images (JPEG JBRD, TIFF, PNG), PDFs (scanned JPEG or uncompressed), Store ZIPs, Video (MP4/AVI/Y4M), and Generic Binary (TAR/SQLite).
                      </p>
                    </div>
                    <label className="btn btn-primary" style={{ cursor: 'pointer' }}>
                      <Icon name="folder_open" size={16} />
                      <span>Select file(s)</span>
                      <input
                        type="file"
                        multiple
                        style={{ display: 'none' }}
                        onChange={(e) => void handleSelectFiles(e.target.files)}
                      />
                    </label>
                  </div>
                </div>
              )}

              {/* STATE 2: File Selected */}
              {compStage === 'selected' && pickedFile && (
                <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: '18px' }}>
                  <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', justifyContent: 'space-between', gap: '12px', borderBottom: '1px solid var(--outline-variant)', paddingBottom: '14px' }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: '12px' }}>
                      <div style={{ width: '40px', height: '40px', background: 'var(--surface-low)', border: '1px solid var(--outline-variant)', borderRadius: '4px', display: 'flex', alignItems: 'center', justifyContent: 'center', color: 'var(--iris-blue)' }}>
                        <Icon name="description" size={20} />
                      </div>
                      <div>
                        <div className="mono" style={{ fontWeight: 600 }}>
                          {pickedFile.name}
                        </div>
                        <div className="stat-sub tabular-nums">{pickedFile.size.toLocaleString()} bytes · Ready for original-first upload</div>
                      </div>
                    </div>
                    <button
                      type="button"
                      className="btn"
                      onClick={() => {
                        setPickedFile(null)
                        setCompStage('initial')
                      }}
                    >
                      Clear
                    </button>
                  </div>

                  <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', justifyContent: 'space-between', gap: '12px' }}>
                    <span className="stat-sub">Original SHA-256 is computed while streaming before candidate optimization starts.</span>
                    <button type="button" className="btn btn-primary" onClick={() => void handleStartCompress()}>
                      <Icon name="bolt" size={16} />
                      <span>Upload &amp; optimize</span>
                    </button>
                  </div>
                </div>
              )}

              {/* STATE 3: Processing */}
              {compStage === 'processing' && (
                <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                    <div>
                      <h2 style={{ margin: '0 0 4px', fontSize: '16px', fontWeight: 600 }}>
                        Uploading &amp; optimizing {pickedFile?.name}...
                      </h2>
                      <div className="stat-sub">
                        {compJob
                          ? `Background job state: ${compJob.job_state} (attempt ${compJob.attempt_count}/${compJob.max_attempts})`
                          : 'Committing identity representation and verifying read-back SHA-256...'}
                      </div>
                    </div>
                    <span className="tag-pill tag-blue">Processing</span>
                  </div>
                  <div className="progress-track" style={{ height: '8px' }}>
                    <div className="progress-fill-blue" style={{ width: '68%' }} />
                  </div>
                </div>
              )}

              {/* STATE 4: Completed with Compression Savings */}
              {compStage === 'completed' && compSummary?.active_representation && (
                <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
                  <div className="alert alert-success" role="alert">
                    <Icon name="check_circle" size={18} />
                    <span>
                      <strong>Stored &amp; Optimized Losslessly!</strong> Compressed with{' '}
                      <code>
                        {compSummary.active_representation.engine}/{compSummary.active_representation.codec}
                      </code>{' '}
                      and verified 100% SHA-256 identical on reconstruction.
                    </span>
                  </div>

                  <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: '18px' }}>
                    <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', justifyContent: 'space-between', gap: '12px', borderBottom: '1px solid var(--outline-variant)', paddingBottom: '14px' }}>
                      <div>
                        <div className="mono" style={{ fontWeight: 600 }}>
                          {compSummary.logical_object.original_filename}
                        </div>
                        <div className="stat-sub">
                          Format: {compSummary.logical_object.detected_format.toUpperCase()} · {compDecision?.reason || 'Verified smaller candidate active'}
                        </div>
                      </div>
                      <div className="btn-group">
                        <button type="button" className="btn btn-primary" onClick={() => setView('files')}>
                          Open in Files
                        </button>
                        <button
                          type="button"
                          className="btn"
                          onClick={() => {
                            setPickedFile(null)
                            setCompStage('initial')
                          }}
                        >
                          Upload another
                        </button>
                      </div>
                    </div>

                    <div className="outcomes-3">
                      <div className="sub-tile">
                        <span className="stat-label">Original size</span>
                        <strong className="stat-value tabular-nums">
                          {formatBytes(compSummary.active_representation.original_size)}
                        </strong>
                      </div>
                      <div className="sub-tile">
                        <span className="stat-label">Stored size</span>
                        <strong className="stat-value tabular-nums">
                          {formatBytes(compSummary.active_representation.stored_size)}
                        </strong>
                      </div>
                      <div className="sub-tile" style={{ background: 'var(--success-bg)', borderColor: 'var(--success)' }}>
                        <span className="stat-label" style={{ color: 'var(--success-text)' }}>
                          Space saved
                        </span>
                        <strong className="stat-value tabular-nums" style={{ color: 'var(--success-text)' }}>
                          {calcSavingsPct(
                            compSummary.active_representation.original_size,
                            compSummary.active_representation.stored_size,
                          ).toFixed(1)}
                          %
                        </strong>
                      </div>
                    </div>
                  </div>
                </div>
              )}

              {/* STATE 5: Retained as Original Identity */}
              {compStage === 'no-savings' && (
                <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
                  <div className="alert alert-warn" role="alert">
                    <Icon name="warning" size={18} />
                    <div>
                      <strong>Stored as Original (`identity`) — Zero Inflation Guaranteed.</strong>
                      <div style={{ marginTop: '4px' }}>
                        {compDecision?.reason ||
                          compJob?.error_details ||
                          'Compression did not achieve beneficial reduction, so IRIS retained your exact uploaded bytes unchanged.'}
                      </div>
                    </div>
                  </div>

                  <div className="card" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: '12px' }}>
                    <button type="button" className="btn btn-primary" onClick={() => setView('files')}>
                      Open in Files
                    </button>
                    <button
                      type="button"
                      className="btn"
                      onClick={() => {
                        setPickedFile(null)
                        setCompStage('initial')
                      }}
                    >
                      Upload another
                    </button>
                  </div>
                </div>
              )}

              {/* STATE 6: Error */}
              {compStage === 'error' && (
                <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
                  <div className="alert alert-error" role="alert">
                    <Icon name="error" size={18} />
                    <span>{compErrorMsg || 'Upload failed or file rejected.'}</span>
                  </div>
                  <div className="card" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                    <span className="stat-sub">Select a valid non-empty file to retry.</span>
                    <button
                      type="button"
                      className="btn btn-primary"
                      onClick={() => {
                        setPickedFile(null)
                        setCompStage('initial')
                      }}
                    >
                      Try another file
                    </button>
                  </div>
                </div>
              )}

              {/* BATCH QUEUE STATE */}
              {compStage === 'batch' && (
                <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: '12px' }}>
                    <div>
                      <h2 className="card-title" style={{ margin: 0 }}>
                        Batch upload ({batchItems.length} files)
                      </h2>
                      <p className="stat-sub" style={{ margin: '2px 0 0' }}>
                        {batchRunning ? 'Streaming original bytes, verifying SHA-256, and optimizing sequentially...' : 'Batch completed cleanly.'}
                      </p>
                    </div>
                    <div className="btn-group">
                      <button type="button" className="btn" onClick={() => setView('files')}>
                        View in Files
                      </button>
                      <button
                        type="button"
                        className="btn btn-primary"
                        disabled={batchRunning}
                        onClick={() => {
                          setBatchItems([])
                          setCompStage('initial')
                        }}
                      >
                        Upload more
                      </button>
                    </div>
                  </div>
                  <div className="table-wrap">
                    <table className="fluent-table">
                      <thead>
                        <tr>
                          <th>Filename</th>
                          <th>Status</th>
                          <th>Engine / Codec</th>
                          <th className="text-right">Original</th>
                          <th className="text-right">Stored</th>
                          <th>Outcome</th>
                        </tr>
                      </thead>
                      <tbody>
                        {batchItems.map((it, i) => (
                          <tr key={`${it.name}-${i}`}>
                            <td style={{ fontWeight: 500 }}>{it.name}</td>
                            <td>
                              {it.status === 'compressed' ? (
                                <span className="tag-pill tag-success">Optimized</span>
                              ) : it.status === 'identity' ? (
                                <span className="tag-pill tag-warn">Identity</span>
                              ) : it.status === 'error' ? (
                                <span className="tag-pill tag-error">Error</span>
                              ) : (
                                <span className="tag-pill tag-blue">{it.status}</span>
                              )}
                            </td>
                            <td className="mono">{it.engine ? `${it.engine}/${it.codec}` : '—'}</td>
                            <td className="text-right mono tabular-nums">{formatBytes(it.size)}</td>
                            <td className="text-right mono tabular-nums">
                              {it.storedSize !== undefined ? formatBytes(it.storedSize) : '—'}
                            </td>
                            <td style={{ fontSize: '12px' }}>{it.message}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </div>
              )}
            </div>
          )}

          {/* VIEW 4: ANALYTICS */}
          {view === 'analytics' && (
            <div className="page-wrap">
              <div>
                <div className="breadcrumb">
                  <button type="button" onClick={() => setView('home')}>
                    IRIS
                  </button>
                  <span>/</span>
                  <span>Analytics</span>
                </div>
                <h1 className="page-title">Storage analytics (MR)</h1>
                <p className="page-desc">
                  Real SQLite-measured storage reduction, optimization outcomes, and live runtime telemetry from the active IRIS instance.
                </p>
              </div>

              <section className="kpi-grid-4">
                <div className="card card-accent-top" style={{ padding: '16px' }}>
                  <div className="stat-label">Original uploaded</div>
                  <div className="stat-value tabular-nums" style={{ marginTop: '4px' }}>
                    {formatBytes(metrics?.total_original_bytes ?? totals.orig)}
                  </div>
                </div>
                <div className="card card-accent-top" style={{ padding: '16px' }}>
                  <div className="stat-label">Physical storage</div>
                  <div className="stat-value tabular-nums" style={{ marginTop: '4px' }}>
                    {formatBytes(metrics?.total_active_stored_bytes ?? totals.stored)}
                  </div>
                </div>
                <div className="card card-accent-top" style={{ padding: '16px' }}>
                  <div className="stat-label">Storage saved</div>
                  <div className="stat-value tabular-nums" style={{ marginTop: '4px', color: 'var(--success)' }}>
                    {formatBytes(metrics?.total_bytes_saved ?? totals.saved)}
                  </div>
                </div>
                <div className="card card-accent-top" style={{ padding: '16px' }}>
                  <div className="stat-label">Net savings %</div>
                  <div className="stat-value tabular-nums" style={{ marginTop: '4px' }}>
                    {(metrics?.space_savings_pct ?? totals.pct).toFixed(1)}%
                  </div>
                </div>
              </section>

              <div className="split-2">
                <article className="card" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
                  <h2 className="card-title">Measured optimization outcomes</h2>
                  <div className="outcomes-3">
                    <div className="sub-tile">
                      <span className="stat-label">Completed</span>
                      <strong className="stat-value tabular-nums">{metrics?.completed_jobs ?? 0}</strong>
                    </div>
                    <div className="sub-tile">
                      <span className="stat-label">Skipped (Identity)</span>
                      <strong className="stat-value tabular-nums">{metrics?.skipped_jobs ?? 0}</strong>
                    </div>
                    <div className="sub-tile">
                      <span className="stat-label">Failed</span>
                      <strong className="stat-value tabular-nums">{metrics?.failed_jobs ?? 0}</strong>
                    </div>
                  </div>
                  <div className="stat-sub">
                    Active representations: {metrics?.active_representations ?? totals.count} · Retired/Superseded:{' '}
                    {metrics?.retired_representations ?? 0}
                  </div>
                </article>

                <article className="card" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
                  <h2 className="card-title">Scheduler &amp; resource budget</h2>
                  <div className="outcomes-3">
                    <div className="sub-tile">
                      <span className="stat-label">Workers</span>
                      <strong className="stat-value tabular-nums" style={{ fontSize: '18px' }}>
                        {resources ? `${resources.active_jobs}/${resources.max_concurrent_jobs}` : '—'}
                      </strong>
                    </div>
                    <div className="sub-tile">
                      <span className="stat-label">Pressure</span>
                      <strong className="stat-value" style={{ fontSize: '18px', textTransform: 'uppercase' }}>
                        {resources?.memory_pressure ?? '—'}
                      </strong>
                    </div>
                    <div className="sub-tile">
                      <span className="stat-label">Go Heap</span>
                      <strong className="stat-value tabular-nums" style={{ fontSize: '18px' }}>
                        {resources ? formatBytes(resources.heap_alloc_bytes) : '—'}
                      </strong>
                    </div>
                  </div>
                  <div className="stat-sub">
                    Global budget: {resources ? `${formatBytes(resources.reserved_memory_bytes)} / ${formatBytes(resources.global_memory_budget_bytes)}` : '—'} ·{' '}
                    CPUs: {resources?.num_cpu ?? '—'}
                  </div>
                </article>
              </div>

              {metrics?.format_breakdown && metrics.format_breakdown.length > 0 && (
                <section style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                  <h2 style={{ margin: 0, fontSize: '18px', fontWeight: 600 }}>Format breakdown (MR)</h2>
                  <div className="table-wrap">
                    <table className="fluent-table">
                      <thead>
                        <tr>
                          <th>Detected format</th>
                          <th className="text-right">Objects</th>
                          <th className="text-right">Original</th>
                          <th className="text-right">Stored</th>
                          <th className="text-right">Saved</th>
                          <th className="text-right">Ratio</th>
                        </tr>
                      </thead>
                      <tbody>
                        {metrics.format_breakdown.map((fm) => (
                          <tr key={fm.format}>
                            <td className="mono" style={{ fontWeight: 600 }}>
                              {fm.format.toUpperCase()}
                            </td>
                            <td className="text-right mono tabular-nums">{fm.object_count}</td>
                            <td className="text-right mono tabular-nums">{formatBytes(fm.original_bytes)}</td>
                            <td className="text-right mono tabular-nums">{formatBytes(fm.stored_bytes)}</td>
                            <td className="text-right mono tabular-nums" style={{ color: fm.saved_bytes > 0 ? 'var(--success)' : 'var(--text-variant)' }}>
                              {formatBytes(fm.saved_bytes)}
                            </td>
                            <td className="text-right mono tabular-nums">{(fm.ratio * 100).toFixed(1)}%</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </section>
              )}

              <section className="card" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: '12px' }}>
                  <div>
                    <h2 className="card-title" style={{ margin: 0 }}>Lifecycle maintenance &amp; durable journal</h2>
                    <p className="stat-sub" style={{ margin: '2px 0 0' }}>
                      Pending GC keys: {gcStats?.pending_deletions ?? 0} · Active read leases: {gcStats?.active_read_leases ?? 0}
                    </p>
                  </div>
                  <div className="btn-group">
                    <button type="button" className="btn" disabled={dictTraining} onClick={() => void handleTrainJsonDict()}>
                      <Icon name="bolt" size={16} />
                      <span>{dictTraining ? 'Training Dict...' : 'Train JSON Zstd Dict'}</span>
                    </button>
                    <button type="button" className="btn btn-primary" disabled={gcRunning} onClick={() => void handleRunSafeGC()}>
                      <Icon name="delete" size={16} />
                      <span>{gcRunning ? 'Running GC...' : 'Run Safe GC Now'}</span>
                    </button>
                  </div>
                </div>

                {sysNotice && (
                  <div className={`alert-banner ${sysNotice.type === 'success' ? 'alert-success' : 'alert-error'}`}>
                    <Icon name={sysNotice.type === 'success' ? 'check_circle' : 'error'} size={18} />
                    <span>{sysNotice.text}</span>
                  </div>
                )}

                {journalEntries.length > 0 && (
                  <div className="table-wrap">
                    <table className="fluent-table">
                      <thead>
                        <tr>
                          <th>Seq</th>
                          <th>Operation</th>
                          <th>Object ID</th>
                          <th>Physical Key</th>
                          <th className="text-right">Committed</th>
                        </tr>
                      </thead>
                      <tbody>
                        {journalEntries.slice(0, 15).map((je) => (
                          <tr key={je.op_id}>
                            <td className="mono tabular-nums">#{je.seq}</td>
                            <td>
                              <span className="tag-pill">{je.op_type}</span>
                            </td>
                            <td className="mono">{je.logical_object_id ? je.logical_object_id.slice(0, 8) : '—'}</td>
                            <td className="mono" style={{ fontSize: '11px' }}>{je.physical_object_key || '—'}</td>
                            <td className="text-right" style={{ fontSize: '12px' }}>
                              {new Date(je.committed_at).toLocaleString()}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </section>
            </div>
          )}
        </main>
      </div>
    </div>
  )
}
