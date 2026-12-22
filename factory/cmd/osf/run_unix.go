//go:build unix

package main

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

// killGroup makes the agent lead its own process group and, when its context
// ends, TERMs the whole group, then KILLs it after WaitDelay. A scoped agent's
// cgroup is killed too: that catches what left the group (setsid).
// ponytail: a pgid freed and reused within WaitDelay would be hit by the late
// KILL; vanishingly rare, a pidfd-based kill if it ever matters.
func killGroup(cmd *exec.Cmd, unit string, scoped bool) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		pid := cmd.Process.Pid
		err := syscall.Kill(-pid, syscall.SIGTERM)
		time.AfterFunc(cmd.WaitDelay, func() {
			syscall.Kill(-pid, syscall.SIGKILL)
			if scoped {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				exec.CommandContext(ctx, "systemctl", "--user", "kill", "--signal=SIGKILL", unit+".scope").Run()
			}
		})
		return err
	}
}
