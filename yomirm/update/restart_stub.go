//go:build !linux || !arm

package update

import "errors"

func Restart(path string) error {
	return errors.New("updating is available on the reMarkable tablet")
}
