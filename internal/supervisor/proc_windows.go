package supervisor

import (
	"os"
	"os/exec"
	"strconv"
)

// killProcessTree ends the process and its children. Package managers such as
// Chocolatey and Scoop install FFmpeg behind a launcher shim, and killing only
// the shim would leave the real encoder publishing.
func killProcessTree(p *os.Process) error {
	if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(p.Pid)).Run(); err != nil {
		return p.Kill()
	}
	return nil
}
