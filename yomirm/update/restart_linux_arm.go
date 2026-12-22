package update

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// Restart keeps the service's PID and original command-line arguments, so the
// launcher and stock UI handoff continue to work without a service restart.
func Restart(path string) error {
	err := syscall.Exec(path, os.Args, os.Environ())
	if restoreErr := os.Rename(path+".previous", path); restoreErr != nil {
		return errors.Join(fmt.Errorf("restart update: %w", err), fmt.Errorf("restore previous binary: %w", restoreErr))
	}
	return fmt.Errorf("restart update: %w (previous binary restored)", err)
}
