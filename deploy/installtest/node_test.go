//go:build installtest

package installtest

import (
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/deploy"
)

// Preparing a Node: the installer's rules for a server, run from the copy
// the pantalan binary carries (deploy.PrepareNode) on a server other than
// the one the installer runs on, the way Node setup runs them.

// prepareNode runs deploy.PrepareNode(arch, "build") on n as root, piped
// into sh.
func prepareNode(t *testing.T, n Node, arch string) Result {
	t.Helper()
	r := n.Run(t, Cmd{Script: "sh -s", Stdin: deploy.PrepareNode(arch, "build"), Timeout: 10 * time.Minute})
	t.Logf("preparing the Node exited %d:\n%s", r.Code, r.Output())
	return r
}

// otherArch is an architecture Pantalan supports that the Nodes aren't.
func otherArch() string {
	if nodeArch == "arm64" {
		return "amd64"
	}
	return "arm64"
}

func TestPreparingABareNodeInstallsDockerCE(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, Bare)

		r := prepareNode(t, n, nodeArch)

		if r.Code != 0 {
			t.Fatalf("preparing the Node exited %d", r.Code)
		}
		if !strings.Contains(r.Output(), "Docker: not installed; Docker CE will be installed from Docker's apt repository.") {
			t.Errorf("the output doesn't say Docker CE is installed")
		}
		sh(t, n, "dpkg-query -W docker-ce docker-buildx-plugin && docker buildx version && systemctl is-enabled docker.service")
		// Only what building needs: no Pantalan, git or install log.
		if out := n.Run(t, Cmd{Script: "ls /usr/local/bin/pantalan /etc/pantalan /var/log/pantalan-install.log; command -v git"}); out.Code == 0 || strings.Contains(out.Stdout, "/") {
			t.Errorf("preparing the Node left more than Docker:\n%s", out.Output())
		}
	})
}

func TestPreparingANodeKeepsAnAcceptableDocker(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		version := sh(t, n, "dpkg-query -W -f '${Version}' docker-ce")

		r := prepareNode(t, n, nodeArch)

		if r.Code != 0 {
			t.Fatalf("preparing the Node exited %d", r.Code)
		}
		if want := "Docker: docker-ce " + version + " is installed and running; using it as it is."; !strings.Contains(r.Output(), want) {
			t.Errorf("the output doesn't say %q", want)
		}
	})
}

// The refusals say what the installer says, and change nothing.

func TestPreparingANodeRefusesDockerIOAndLeavesItAlone(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerConflictDockerIO)
		before := hostState(t, n)

		r := prepareNode(t, n, nodeArch)

		assertFailedNaming(t, r, "pantalan-install: docker.io is installed. Pantalan needs Docker CE from Docker's apt repository (28 or newer) and never removes a Docker for you.")
		assertUntouched(t, n, before)
	})
}

func TestPreparingANodeRefusesDockerCEOlderThan28(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		onlyOn(t, d, "debian-12", "ubuntu-24.04")
		n := substrate.Boot(t, d, DockerConflictOldDockerCE)
		version := sh(t, n, "dpkg-query -W -f '${Version}' docker-ce")
		before := hostState(t, n)

		r := prepareNode(t, n, nodeArch)

		assertFailedNaming(t, r, "pantalan-install: docker-ce "+version+" is installed, and Pantalan needs 28 or newer. Pantalan never upgrades an existing Docker")
		assertUntouched(t, n, before)
	})
}

func TestPreparingANodeRefusesAnUnsupportedDistro(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		onlyOn(t, d, "debian-12")
		n := substrate.Boot(t, d, Bare)
		sh(t, n, `sed -i -e 's/^VERSION_ID=.*/VERSION_ID="11"/' -e 's/^PRETTY_NAME=.*/PRETTY_NAME="Debian GNU\/Linux 11 (bullseye)"/' /etc/os-release`)
		before := hostState(t, n)

		r := prepareNode(t, n, nodeArch)

		assertFailedNaming(t, r, "pantalan-install: Debian GNU/Linux 11 (bullseye) isn't supported. Pantalan supports Debian 12, Debian 13, Ubuntu 24.04 LTS and Ubuntu 26.04 LTS.")
		assertUntouched(t, n, before)
	})
}

func TestPreparingANodeOfAnotherArchitectureIsRefused(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		onlyOn(t, d, "debian-12")
		n := substrate.Boot(t, d, Bare)
		before := hostState(t, n)

		r := prepareNode(t, n, otherArch())

		assertFailedNaming(t, r, "this server is "+nodeArch+", and Pantalan's Node is "+otherArch())
		assertUntouched(t, n, before)
	})
}
