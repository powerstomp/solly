//go:build nopackageupdate

package main

import (
	"errors"
	"io"
)

func runUpdate(_ []string, _ io.Writer) error {
	return errors.New("solly update is disabled in packaged builds; upgrade via your package manager")
}
