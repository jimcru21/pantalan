// Package deploy carries the installer, install.sh, in the pantalan binary,
// so Node setup runs the installer's own rules for a server on a server
// Pantalan adds. There is one copy of the rules: the release's install.sh
// is this file.
package deploy

import _ "embed"

//go:embed install.sh
var installScript string

// InstalledDataDirScript resolves the same layout for offline Local recovery
// as the standalone installer, without running any installer steps.
func InstalledDataDirScript() string {
	return "PANTALAN_INSTALL_NO_MAIN=1\n" + installScript + "\nresolve_installed_layout\nprintf '%s\\n' \"$DATA_DIR\"\n"
}

// PrepareNode is a script for sh, run as root on a server Pantalan adds as
// a Node: install.sh's prepare_node. It refuses the server with the
// installer's own messages (distro, systemd, architecture, Docker), and
// otherwise installs Docker CE when the server has none and starts it.
// arch is the architecture the server must have, as GOARCH spells it;
// empty accepts either one Pantalan supports. role is the Node's: an App
// Node ("app") is also refused while ports 80 or 443 are in use, and gets
// Docker's live-restore.
func PrepareNode(arch, role string) string {
	return "PANTALAN_INSTALL_NO_MAIN=1\n" + installScript + "\nprepare_node '" + arch + "' '" + role + "'\n"
}
