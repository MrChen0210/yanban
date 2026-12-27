//go:build windows

package main

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

// BATCH10: Windows Job Object 资源治理（纯 kernel32 syscall，无第三方依赖）。
// - 每个沙箱子进程启动后立即放入独立 Job（KILL_ON_JOB_CLOSE + ACTIVE_PROCESS + JOB_MEMORY）；
// - 超时/取消调用 TerminateJobObject 整树终止；正常退出后关闭 Job 句柄，
//   KILL_ON_JOB_CLOSE 会清理脚本遗留的后台子进程，不留孤儿；
// - Job 创建/设置/分配失败时返回错误，由上层明确标记 job_degraded 并回退 taskkill /T。

type sandboxJob struct {
	handle syscall.Handle
	limits sandboxJobLimits
}

type jobBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobIOCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobExtendedLimitInformation struct {
	BasicLimitInformation jobBasicLimitInformation
	IoInfo                jobIOCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type jobBasicAccountingInformation struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

var (
	sandboxKernel32                = syscall.NewLazyDLL("kernel32.dll")
	sandboxProcCreateJobObjectW    = sandboxKernel32.NewProc("CreateJobObjectW")
	sandboxProcSetInformationJob   = sandboxKernel32.NewProc("SetInformationJobObject")
	sandboxProcAssignProcessToJob  = sandboxKernel32.NewProc("AssignProcessToJobObject")
	sandboxProcTerminateJobObject  = sandboxKernel32.NewProc("TerminateJobObject")
	sandboxProcQueryInformationJob = sandboxKernel32.NewProc("QueryInformationJobObject")
	sandboxProcOpenProcess         = sandboxKernel32.NewProc("OpenProcess")
	sandboxProcCloseHandle         = sandboxKernel32.NewProc("CloseHandle")
)

const (
	jobObjectBasicAccountingInfoClass      = 1
	jobObjectExtendedLimitInformationClass = 9

	jobObjectLimitActiveProcess = 0x00000008
	jobObjectLimitJobMemory     = 0x00000200
	jobObjectLimitKillOnClose   = 0x00002000

	processTerminate = 0x0001
	processSetQuota  = 0x0100
)

func sandboxJobCapabilityName() string { return "windows_job_object" }

func sandboxFallbackTreeKillName() string { return "taskkill_tree" }

func newSandboxJob(limits sandboxJobLimits) (*sandboxJob, error) {
	if limits.MaxProcesses == 0 {
		limits.MaxProcesses = sandboxDefaultJobMaxProcesses
	}
	if limits.MaxMemoryBytes == 0 {
		limits.MaxMemoryBytes = sandboxDefaultJobMaxMemoryBytes
	}
	h, _, e := sandboxProcCreateJobObjectW.Call(0, 0)
	if h == 0 {
		return nil, fmt.Errorf("CreateJobObjectW failed: %w", e)
	}
	job := &sandboxJob{handle: syscall.Handle(h), limits: limits}
	var info jobExtendedLimitInformation
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnClose | jobObjectLimitActiveProcess | jobObjectLimitJobMemory
	info.BasicLimitInformation.ActiveProcessLimit = limits.MaxProcesses
	info.JobMemoryLimit = uintptr(limits.MaxMemoryBytes)
	r, _, se := sandboxProcSetInformationJob.Call(
		uintptr(job.handle), uintptr(jobObjectExtendedLimitInformationClass),
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info),
	)
	if r == 0 {
		_ = syscall.CloseHandle(job.handle)
		return nil, fmt.Errorf("SetInformationJobObject failed: %w", se)
	}
	return job, nil
}

func (j *sandboxJob) assignProcess(pid int) error {
	if j == nil || j.handle == 0 {
		return errors.New("job object not initialized")
	}
	if pid <= 0 {
		return errors.New("invalid process id")
	}
	ph, _, e := sandboxProcOpenProcess.Call(processSetQuota|processTerminate, 0, uintptr(uint32(pid)))
	if ph == 0 {
		return fmt.Errorf("OpenProcess(%d) failed: %w", pid, e)
	}
	defer sandboxProcCloseHandle.Call(ph)
	r, _, ae := sandboxProcAssignProcessToJob.Call(uintptr(j.handle), ph)
	if r == 0 {
		return fmt.Errorf("AssignProcessToJobObject failed (pid=%d ph=0x%x job=0x%x): %w", pid, ph, uintptr(j.handle), ae)
	}
	return nil
}

func (j *sandboxJob) terminate() {
	if j == nil || j.handle == 0 {
		return
	}
	_, _, _ = sandboxProcTerminateJobObject.Call(uintptr(j.handle), 1)
}

func (j *sandboxJob) close() {
	if j == nil || j.handle == 0 {
		return
	}
	_ = syscall.CloseHandle(j.handle)
	j.handle = 0
}

func (j *sandboxJob) stats() sandboxJobStats {
	var out sandboxJobStats
	if j == nil || j.handle == 0 {
		return out
	}
	var acct jobBasicAccountingInformation
	r, _, _ := sandboxProcQueryInformationJob.Call(
		uintptr(j.handle), uintptr(jobObjectBasicAccountingInfoClass),
		uintptr(unsafe.Pointer(&acct)), unsafe.Sizeof(acct), 0,
	)
	if r != 0 {
		// Windows 语义（JOBOBJECT_BASIC_LIMIT_INFORMATION.ActiveProcessLimit）：
		// 尝试把新子进程关联进 Job 时系统会先递增 ActiveProcesses 计数；若超过上限，
		// 新进程被终止且关联失败，但该计数要等被拒进程彻底退出且所有进程句柄关闭后才回落。
		// 因此采样可能瞬时读到 limit+1（被拒绝的创建尝试，并非真正同时活跃的进程）。
		// 峰值口径按“被 Job 接纳的活跃进程数”计：受 ActiveProcessLimit 约束，上限为限额；
		// 拒绝尝试由限额语义处理，不计入活跃进程峰值（否则会把被拒尝试误报成并发 2 个进程）。
		active := acct.ActiveProcesses
		if j.limits.MaxProcesses > 0 && active > j.limits.MaxProcesses {
			active = j.limits.MaxProcesses
		}
		out.ActiveProcesses = active
		out.PeakProcesses = active
	}
	var ext jobExtendedLimitInformation
	r, _, _ = sandboxProcQueryInformationJob.Call(
		uintptr(j.handle), uintptr(jobObjectExtendedLimitInformationClass),
		uintptr(unsafe.Pointer(&ext)), unsafe.Sizeof(ext), 0,
	)
	if r != 0 {
		out.PeakMemoryBytes = uint64(ext.PeakJobMemoryUsed)
	}
	return out
}
