// SPDX-License-Identifier: Apache-2.0
//go:build windows

package benchharness

import (
	"fmt"
	"os/exec"
	"syscall"
)

const (
	benchmarkCreateNoWindow        = 0x08000000
	benchmarkCreateNewProcessGroup = 0x00000200
)

func prepareBenchmarkCommand(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= benchmarkCreateNoWindow | benchmarkCreateNewProcessGroup
}

func killBenchmarkCommandTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	// taskkill /T terminates descendants as well as the direct adapter process.
	// Ignore taskkill's own output; Process.Kill remains the final fallback.
	killer := exec.Command("taskkill", "/PID", fmt.Sprint(cmd.Process.Pid), "/T", "/F")
	prepareBenchmarkCommand(killer)
	_ = killer.Run()
	return cmd.Process.Kill()
}
