package lambdalimits

import (
	"fmt"
	"strconv"
	"syscall"
)

// receive reads the secret from the pipe whose number is given, and closes it.
func receive(number string) ([]byte, error) {
	open, err := strconv.Atoi(number)
	if err != nil {
		return nil, fmt.Errorf("%s has no number of a pipe", pipeVariable)
	}
	var stat syscall.Stat_t
	if err := syscall.Fstat(open, &stat); err != nil {
		return nil, fmt.Errorf("look at the pipe: %w", err)
	}
	if stat.Mode&syscall.S_IFMT != syscall.S_IFIFO {
		return nil, fmt.Errorf("%s has the number of something that is not a pipe", pipeVariable)
	}
	defer func() { _ = syscall.Close(open) }()
	// All of it was written at once, before this program began, so one read gets it.
	if err := syscall.SetNonblock(open, true); err != nil {
		return nil, fmt.Errorf("set up the pipe: %w", err)
	}
	secret := make([]byte, maxSecret)
	n, err := syscall.Read(open, secret)
	if err != nil {
		return nil, fmt.Errorf("read the pipe: %w", err)
	}
	return secret[:n], nil
}
