package main

// BATCH10: 沙箱 Windows Job Object 资源治理共享类型与默认值。
// Windows 实现见 wails_sandbox_job_windows.go；其他平台为明确 unsupported 降级桩。

type sandboxJobLimits struct {
	MaxProcesses   uint32 `json:"max_processes,omitempty"`
	MaxMemoryBytes uint64 `json:"max_memory_bytes,omitempty"`
}

type sandboxJobStats struct {
	ActiveProcesses uint32 `json:"active_processes"`
	PeakProcesses   uint32 `json:"peak_processes"`
	PeakMemoryBytes uint64 `json:"peak_memory_bytes"`
}

const (
	sandboxDefaultJobMaxProcesses   uint32 = 16
	sandboxDefaultJobMaxMemoryBytes uint64 = 512 << 20 // 512MB
)
