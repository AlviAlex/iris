package controller

import (
	"runtime"
	"sync"
)

// MemoryPressure categorizes current memory utilization relative to budget.
type MemoryPressure string

const (
	PressureLow      MemoryPressure = "low"
	PressureModerate MemoryPressure = "moderate"
	PressureHigh     MemoryPressure = "high"
)

// ResourceSnapshot captures live CPU, memory, and worker-pool state.
type ResourceSnapshot struct {
	NumCPU                  int            `json:"num_cpu"`
	HeapAllocBytes          uint64         `json:"heap_alloc_bytes"`
	HeapSysBytes            uint64         `json:"heap_sys_bytes"`
	MaxConcurrentJobs       int            `json:"max_concurrent_jobs"`
	ActiveJobs              int            `json:"active_jobs"`
	PendingJobs             int            `json:"pending_jobs"`
	GlobalMemoryBudgetBytes int64          `json:"global_memory_budget_bytes"`
	ReservedMemoryBytes     int64          `json:"reserved_memory_bytes"`
	AvailableMemoryBytes    int64          `json:"available_memory_bytes"`
	MemoryPressure          MemoryPressure `json:"memory_pressure"`
}

// Monitor tracks active worker reservations and Go runtime memory stats.
type Monitor struct {
	mu                      sync.Mutex
	maxConcurrentJobs       int
	globalMemoryBudgetBytes int64
	activeJobs              int
	reservedMemoryBytes     int64
}

// NewMonitor creates a Resource Monitor enforcing concurrency and global memory budgets.
func NewMonitor(maxConcurrentJobs int, globalMemoryBudgetBytes int64) *Monitor {
	if maxConcurrentJobs <= 0 {
		maxConcurrentJobs = 2
	}
	if globalMemoryBudgetBytes <= 0 {
		globalMemoryBudgetBytes = 256 << 20 // 256 MiB
	}
	return &Monitor{
		maxConcurrentJobs:       maxConcurrentJobs,
		globalMemoryBudgetBytes: globalMemoryBudgetBytes,
	}
}

// CanReserve reports whether a worker slot and memBytes are currently available.
func (m *Monitor) CanReserve(memBytes int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if memBytes < 0 {
		memBytes = 0
	}
	return m.activeJobs < m.maxConcurrentJobs && m.reservedMemoryBytes+memBytes <= m.globalMemoryBudgetBytes
}

// TryReserve attempts to reserve a worker slot and memBytes from the global budget.
func (m *Monitor) TryReserve(memBytes int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if memBytes < 0 {
		memBytes = 0
	}
	if m.activeJobs >= m.maxConcurrentJobs {
		return false
	}
	if m.reservedMemoryBytes+memBytes > m.globalMemoryBudgetBytes {
		return false
	}
	m.activeJobs++
	m.reservedMemoryBytes += memBytes
	return true
}

// Release frees a previously reserved worker slot and memory budget.
func (m *Monitor) Release(memBytes int64) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.activeJobs > 0 {
		m.activeJobs--
	}
	m.reservedMemoryBytes -= memBytes
	if m.reservedMemoryBytes < 0 {
		m.reservedMemoryBytes = 0
	}
}

// Snapshot returns a point-in-time view of system and scheduler resources.
func (m *Monitor) Snapshot(pendingJobs int) ResourceSnapshot {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	m.mu.Lock()
	active := m.activeJobs
	reserved := m.reservedMemoryBytes
	maxJobs := m.maxConcurrentJobs
	budget := m.globalMemoryBudgetBytes
	m.mu.Unlock()

	avail := budget - reserved
	if avail < 0 {
		avail = 0
	}

	pressure := PressureLow
	usedRatio := float64(reserved) / float64(budget)
	if usedRatio >= 0.80 || uint64(budget) < ms.HeapAlloc {
		pressure = PressureHigh
	} else if usedRatio >= 0.50 || active >= maxJobs {
		pressure = PressureModerate
	}

	return ResourceSnapshot{
		NumCPU:                  runtime.NumCPU(),
		HeapAllocBytes:          ms.HeapAlloc,
		HeapSysBytes:            ms.HeapSys,
		MaxConcurrentJobs:       maxJobs,
		ActiveJobs:              active,
		PendingJobs:             pendingJobs,
		GlobalMemoryBudgetBytes: budget,
		ReservedMemoryBytes:     reserved,
		AvailableMemoryBytes:    avail,
		MemoryPressure:          pressure,
	}
}

