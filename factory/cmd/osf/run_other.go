//go:build !unix

package main

import "os/exec"

// killGroup: no process groups here; the default kill of the agent's own pid stands.
func killGroup(*exec.Cmd, string, bool) {}
