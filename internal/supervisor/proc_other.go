//go:build !windows

package supervisor

import "os"

// killProcessTree ends the process. FFmpeg runs directly on these systems.
func killProcessTree(p *os.Process) error { return p.Kill() }
