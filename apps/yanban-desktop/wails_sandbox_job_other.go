//go:build !windows

package main

import (
	"fmt"
	"runtime"
)

// 非 Windows 平台：Job Object 明确 unsupported，沙箱以降级状态标注，不假称已隔离。
type sandboxJob struct{}

func sandboxJobCapabilityName() string { return "unsupported" }

func sandboxFallbackTreeKillName() string { return "process_kill" }

func newSandboxJob(sandboxJobLimits) (*sandboxJob, error) {
	return nil, fmt.Errorf("windows_job_object unsupported on %s", runtime.GOOS)
}

func (j *sandboxJob) assignProcess(int) error {
	return fmt.Errorf("windows_job_object unsupported on %s", runtime.GOOS)
}
func (j *sandboxJob) terminate()             {}
func (j *sandboxJob) close()                 {}
func (j *sandboxJob) stats() sandboxJobStats { return sandboxJobStats{} }
