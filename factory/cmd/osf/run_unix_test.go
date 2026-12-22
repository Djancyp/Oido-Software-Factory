//go:build unix

package main

import (
	"bytes"
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAgentCmd(t *testing.T) {
	scope := func(l limits) limits { l.scoped = true; return l }
	pre := []string{"systemd-run", "--user", "--scope", "--quiet", "--collect", "--unit=osf-X-1-1"}
	for _, c := range []struct {
		name string
		lim  limits
		want []string
	}{
		{"both", scope(limits{mem: "4G", cpu: "200%"}), append(slices.Clone(pre), "-p", "MemoryMax=4G", "-p", "CPUQuota=200%", "--", "claude", "-p")},
		{"mem only", scope(limits{mem: "4G", cpu: "0"}), append(slices.Clone(pre), "-p", "MemoryMax=4G", "--", "claude", "-p")},
		{"no systemd", limits{mem: "4G", cpu: "200%"}, []string{"claude", "-p"}},
		{"both off", scope(limits{mem: "0", cpu: "0"}), []string{"claude", "-p"}},
		{"unset", scope(limits{}), []string{"claude", "-p"}},
	} {
		cmd := agentCmd(context.Background(), c.lim, "osf-X-1-1", "claude", "-p")
		if !slices.Equal(cmd.Args, c.want) {
			t.Errorf("%s: args %q, want %q", c.name, cmd.Args, c.want)
		}
		if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid || cmd.Cancel == nil {
			t.Errorf("%s: must lead a process group and kill it", c.name)
		}
	}
}

func TestLimitsValidate(t *testing.T) {
	for _, mem := range []string{"512M", "0", "4G", "16T", defaultMem} {
		if err := (limits{mem: mem, cpu: defaultCPU}).validate(); err != nil {
			t.Errorf("--mem %s: %v", mem, err)
		}
	}
	for _, cpu := range []string{"150%", "0", "800%", defaultCPU} {
		if err := (limits{mem: defaultMem, cpu: cpu}).validate(); err != nil {
			t.Errorf("--cpu %s: %v", cpu, err)
		}
	}
	for _, mem := range []string{"4GB", "-1", "4", "", "G"} {
		if err := (limits{mem: mem, cpu: "0"}).validate(); err == nil || !strings.Contains(err.Error(), "--mem") {
			t.Errorf("--mem %q accepted: %v", mem, err)
		}
	}
	for _, cpu := range []string{"200", "-1", "1.5%", "", "%"} {
		if err := (limits{mem: "0", cpu: cpu}).validate(); err == nil || !strings.Contains(err.Error(), "--cpu") {
			t.Errorf("--cpu %q accepted: %v", cpu, err)
		}
	}
}

// Without a usable systemd-run: one log line, no scope.
func TestLimitsProbeOff(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	l := limits{mem: defaultMem, cpu: defaultCPU}
	l.probe(context.Background())
	if l.scoped || strings.Count(buf.String(), "resource limits off: ") != 1 || !strings.Contains(buf.String(), "agents run unconstrained (--mem/--cpu ignored)") {
		t.Fatalf("scoped %v, log %q", l.scoped, buf.String())
	}
	buf.Reset()
	(&limits{mem: "0", cpu: "0"}).probe(context.Background()) // nothing to limit: nothing to say
	if buf.Len() != 0 {
		t.Fatalf("logged with both limits off: %q", buf.String())
	}
}

// A timeout kills the agent's whole group: its background child too.
func TestAgentGroupKill(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "child")
	script := filepath.Join(tmp, "agent")
	os.WriteFile(script, []byte("#!/bin/sh\nsleep 300 &\necho $! > "+pidFile+"\nsleep 300\n"), 0o755)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := agentCmd(ctx, limits{}, "osf-T-1-1", script)
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err == nil {
		t.Fatal("agent should have been stopped")
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	for range 50 { // the signal lands first, the reaping a moment later
		if exec.Command("kill", "-0", strconv.Itoa(pid)).Run() != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("child %d outlived the agent", pid)
}
