//go:build !windows

package appupdate

import "errors"

// CanInstall says whether Run works on this system.
const CanInstall = false

func Run(string) error { return errors.New("the installer is for Windows") }
