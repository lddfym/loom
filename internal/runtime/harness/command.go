package harness

import (
	"os"
	"os/exec"
)

func Command(spec Spec, opts OpenOptions, args []string) *exec.Cmd {
	cmd := exec.Command(spec.Command, args...)
	cmd.Dir = opts.Cwd
	cmd.Env = append(append(os.Environ(), spec.Env...), opts.Env...)
	return cmd
}
