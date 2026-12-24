package appupdate

import "os/exec"

// CanInstall says whether Run works on this system.
const CanInstall = true

// Run starts the installer and returns. It shows its progress, asks this copy of the app to
// quit, replaces it and starts the new one.
func Run(path string) error {
	return exec.Command(path, "/SILENT", "/SUPPRESSMSGBOXES", "/NORESTART").Start()
}
