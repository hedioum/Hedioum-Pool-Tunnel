//go:build !darwin && !windows && (!linux || android)

package client

import "errors"

func bindToInterface(int, string, int) error {
	return errors.New("full-system mode is only supported on macOS")
}
