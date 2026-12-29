package launch

import (
	"fmt"
	"os"
	"strconv"
	"syscall"
)

// run replaces the process with the program, which gets the secret through a pipe. It
// returns only if that failed.
func run(path string, secret []byte, environ []string) error {
	// Not to block: nobody reads yet, so a secret that does not fit has to be an error.
	var pipe [2]int
	if err := syscall.Pipe2(pipe[:], syscall.O_CLOEXEC|syscall.O_NONBLOCK); err != nil {
		return fmt.Errorf("make a pipe: %w", err)
	}
	n, err := syscall.Write(pipe[1], secret)
	_ = syscall.Close(pipe[1])
	if err != nil {
		return fmt.Errorf("write the credentials to a pipe: %w", err)
	}
	if n != len(secret) {
		return fmt.Errorf("the pipe took only %d of the %d bytes of the credentials", n, len(secret))
	}
	// Exec closes the pipe itself, but not a copy.
	open, err := syscall.Dup(pipe[0])
	if err != nil {
		return fmt.Errorf("copy the pipe: %w", err)
	}
	args := append([]string{path}, os.Args[1:]...)
	err = syscall.Exec(path, args, append(environ, pipeVariable+"="+strconv.Itoa(open))) // #nosec G702 -- the path is that of rdk's own zip
	return fmt.Errorf("start %s: %w", path, err)
}
