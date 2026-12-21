package publishedports

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	dockerServiceGroup = "system.slice/docker.service"
	proxyMarkMask      = 0xff000000
	proxyMarkPrefix    = 0x52000000
)

var errUnsupportedDockerGroup = errors.New("unsupported Docker service configuration")

// ProxyBinding identifies both ends of a Docker userland proxy.
type ProxyBinding struct {
	Address       netip.Addr
	Port          int
	Protocol      string
	Destinations  []netip.Addr
	ContainerPort int
}

type proxyInvocation struct {
	ProxyBinding
	destination netip.Addr
}

// DockerGroup verifies a running, rootful systemd Docker daemon on cgroup v2.
func DockerGroup(ctx context.Context) (string, error) {
	if err := checkDockerGroup(dockerServiceGroup); err != nil {
		return "", err
	}
	out, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "--system", "show", "--property=Id,ActiveState,ControlGroup,MainPID", "docker.service").Output()
	if err != nil {
		return "", fmt.Errorf("query Docker systemd service: %w", err)
	}
	props := make(map[string]string, 4)
	for line := range strings.SplitSeq(string(out), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			props[key] = value
		}
	}
	if props["Id"] != "docker.service" {
		return "", fmt.Errorf("%w: expected the system docker.service unit", errUnsupportedDockerGroup)
	}
	pid, err := strconv.Atoi(props["MainPID"])
	if props["ActiveState"] != "active" || err != nil || pid <= 1 {
		return "", errors.New("the Docker system service is not running")
	}
	if props["ControlGroup"] != "/"+dockerServiceGroup {
		return "", fmt.Errorf("%w: expected cgroup /%s", errUnsupportedDockerGroup, dockerServiceGroup)
	}
	p, err := openDockerProcess(pid)
	if err != nil {
		return "", err
	}
	defer p.close()
	if err := p.verify(dockerServiceGroup, "dockerd"); err != nil {
		return "", err
	}
	args, err := os.ReadFile(p.file("cmdline"))
	if err != nil {
		return "", err
	}
	if err := verifyDockerArgs(string(args)); err != nil {
		return "", err
	}
	if err := p.checkNonProxyListeners(ctx, true); err != nil {
		return "", fmt.Errorf("verify dockerd listeners: %w", err)
	}
	pids, err := dockerPIDs(dockerServiceGroup)
	if err != nil {
		return "", err
	}
	for _, other := range pids {
		if other == pid {
			continue
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err := verifyDockerServiceMember(ctx, other); err != nil {
			return "", fmt.Errorf("verify Docker service member PID %d: %w", other, err)
		}
	}
	if err := p.inGroup(dockerServiceGroup); err != nil {
		return "", err
	}
	return dockerServiceGroup, nil
}

func verifyDockerArgs(cmdline string) error {
	argv := strings.Split(cmdline, "\x00")
	for i := 1; i < len(argv)-1; i++ {
		flag, value, assigned := strings.Cut(strings.TrimLeft(argv[i], "-"), "=")
		switch flag {
		case "allow-direct-routing":
			if !assigned || value != "false" {
				return fmt.Errorf("%w: Docker uses the %s flag", errUnsupportedDockerGroup, argv[i])
			}
		case "config-file":
			if !assigned && i+1 < len(argv)-1 {
				i++
				value = argv[i]
			}
			if value != "/etc/docker/daemon.json" {
				return fmt.Errorf("%w: Docker uses a nonstandard daemon configuration path", errUnsupportedDockerGroup)
			}
		}
	}
	return nil
}

// MarkProxy returns the verified listener's cookie, or zero if it has no proxy.
func MarkProxy(ctx context.Context, group string, binding ProxyBinding, mark uint32, owned map[uint64]uint32, claim func(uint64) error, confirm func(context.Context) error) (uint64, error) {
	if !binding.validTuple() || len(binding.Destinations) == 0 || mark&proxyMarkMask != proxyMarkPrefix {
		return 0, errors.New("invalid Docker proxy approval")
	}
	for _, addr := range binding.Destinations {
		if !validProxyAddress(addr) || addr.IsUnspecified() {
			return 0, errors.New("invalid Docker proxy destination")
		}
	}
	pids, err := dockerPIDs(group)
	if err != nil {
		return 0, err
	}
	var selected *dockerProcess
	listener := -1
	for _, pid := range pids {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		p, b, err := openDockerProxy(pid, group)
		if err != nil {
			return 0, err
		}
		if p == nil {
			continue
		}
		if !b.sameHost(binding) {
			p.close()
			continue
		}
		if selected != nil || b.ContainerPort != binding.ContainerPort || !slices.Contains(binding.Destinations, b.destination) {
			p.close()
			return 0, errors.New("ambiguous or changed Docker proxy mapping")
		}
		defer p.close()
		selected = p
		listener, err = p.listener(ctx, binding)
		if err != nil {
			return 0, fmt.Errorf("verify Docker proxy listener: %w", err)
		}
		defer unix.Close(listener)
	}
	if selected == nil {
		return 0, nil
	}
	// The duplicated fd cannot follow a reused PID, fd number or host port.
	if err := confirm(ctx); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := selected.inGroup(group); err != nil {
		return 0, err
	}
	cookie, err := unix.GetsockoptUint64(listener, unix.SOL_SOCKET, unix.SO_COOKIE)
	if err != nil || cookie == 0 {
		return 0, errors.Join(errors.New("could not identify the Docker proxy socket"), err)
	}
	current, err := unix.GetsockoptInt(listener, unix.SOL_SOCKET, unix.SO_MARK)
	if err != nil {
		return 0, fmt.Errorf("read Docker proxy socket mark: %w", err)
	}
	if current != 0 {
		if uint32(current) != mark || owned[cookie] != mark {
			return 0, errors.New("Docker proxy socket already has an unrelated mark")
		}
		return cookie, nil
	}
	if err := claim(cookie); err != nil {
		return 0, err
	}
	if err := unix.SetsockoptInt(listener, unix.SOL_SOCKET, unix.SO_MARK, int(mark)); err != nil {
		return 0, fmt.Errorf("mark Docker proxy listener: %w", err)
	}
	return cookie, nil
}

// ClearProxyMarks clears only the listener identities that Pantalan tagged.
func ClearProxyMarks(ctx context.Context, group string, owned map[uint64]uint32) error {
	if len(owned) == 0 {
		return nil
	}
	pids, err := dockerPIDs(group)
	if errors.Is(err, os.ErrNotExist) {
		return nil // No service cgroup or sockets remain.
	}
	if err != nil {
		return err
	}
	var result error
	for _, pid := range pids {
		if err := ctx.Err(); err != nil {
			return errors.Join(result, err)
		}
		p, binding, err := openDockerProxy(pid, group)
		if p != nil {
			err = p.sockets(ctx, func(fd int) error {
				b, _, err := proxySocket(fd)
				if err != nil || !b.sameHost(binding.ProxyBinding) {
					return err
				}
				mark, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_MARK)
				if err != nil || uint32(mark)&proxyMarkMask != proxyMarkPrefix {
					return err
				}
				cookie, err := unix.GetsockoptUint64(fd, unix.SOL_SOCKET, unix.SO_COOKIE)
				if err != nil || owned[cookie] != uint32(mark) {
					return err
				}
				if err := p.inGroup(group); err != nil {
					return err
				}
				return unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_MARK, 0)
			})
			p.close()
		}
		if err != nil && !processGone(err) {
			result = errors.Join(result, fmt.Errorf("clear Docker proxy marks for PID %d: %w", pid, err))
		}
	}
	return result
}

func checkDockerGroup(group string) error {
	if group != dockerServiceGroup {
		return fmt.Errorf("%w: unexpected Docker service cgroup", errUnsupportedDockerGroup)
	}
	var fs unix.Statfs_t
	if err := unix.Statfs("/sys/fs/cgroup", &fs); err != nil {
		return fmt.Errorf("inspect cgroup mount: %w", err)
	}
	if fs.Type != unix.CGROUP2_SUPER_MAGIC {
		return fmt.Errorf("%w: cgroup v2 is required", errUnsupportedDockerGroup)
	}
	return nil
}

func dockerPIDs(group string) ([]int, error) {
	if err := checkDockerGroup(group); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", group, "cgroup.procs"))
	if err != nil {
		return nil, err
	}
	var pids []int
	for field := range strings.FieldsSeq(string(data)) {
		pid, err := strconv.Atoi(field)
		if err != nil || pid <= 1 {
			return nil, errors.New("unexpected PID in Docker service cgroup")
		}
		pids = append(pids, pid)
	}
	slices.Sort(pids)
	return slices.Compact(pids), nil
}

type dockerProcess struct {
	pidfd int
	proc  *os.File
}

func openDockerProcess(pid int) (*dockerProcess, error) {
	pidfd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, fmt.Errorf("open pidfd for PID %d: %w", pid, err)
	}
	proc, err := os.Open("/proc/" + strconv.Itoa(pid))
	if err != nil {
		unix.Close(pidfd)
		return nil, err
	}
	p := &dockerProcess{pidfd: pidfd, proc: proc}
	// If /proc resolved a recycled PID, the original pidfd is already readable.
	if err := p.alive(); err != nil {
		p.close()
		return nil, err
	}
	return p, nil
}

func (p *dockerProcess) close() {
	p.proc.Close()
	unix.Close(p.pidfd)
}

func (p *dockerProcess) file(name string) string {
	return "/proc/self/fd/" + strconv.FormatUint(uint64(p.proc.Fd()), 10) + "/" + name
}

func (p *dockerProcess) alive() error {
	fds := [1]unix.PollFd{{Fd: int32(p.pidfd), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds[:], 0)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if n != 0 {
			return unix.ESRCH
		}
		return nil
	}
}

func (p *dockerProcess) inGroup(group string) error {
	cgroup, err := os.ReadFile(p.file("cgroup"))
	if err != nil {
		return err
	}
	if string(cgroup) != "0::/"+group+"\n" {
		return fmt.Errorf("%w: process is not in the Docker service cgroup", errUnsupportedDockerGroup)
	}
	return p.alive()
}

func (p *dockerProcess) verify(group, name string) error {
	if err := p.inGroup(group); err != nil {
		return err
	}
	actual, err := os.Stat(p.file("exe"))
	if err != nil {
		return err
	}
	trusted := false
	for _, dir := range [...]string{"/usr/bin", "/usr/sbin", "/usr/local/bin"} {
		installed, err := os.Stat(filepath.Join(dir, name))
		if err == nil && os.SameFile(actual, installed) && installed.Mode().IsRegular() && installed.Mode().Perm()&0022 == 0 && installed.Sys().(*syscall.Stat_t).Uid == 0 {
			trusted = true
			break
		}
	}
	if !trusted {
		return fmt.Errorf("%w: unrecognized %s executable", errUnsupportedDockerGroup, name)
	}
	status, err := os.ReadFile(p.file("status"))
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(string(status), "\n") {
		if line, ok := strings.CutPrefix(line, "Uid:"); ok {
			ids := strings.Fields(line)
			if len(ids) != 4 || ids[0] != "0" || ids[1] != "0" || ids[2] != "0" || ids[3] != "0" {
				break
			}
			for _, ns := range [...]string{"net", "user"} {
				ours, err := os.Stat("/proc/self/ns/" + ns)
				if err != nil {
					return err
				}
				theirs, err := os.Stat(p.file("ns/" + ns))
				if err != nil {
					return err
				}
				if !os.SameFile(ours, theirs) {
					return fmt.Errorf("%w: %s is not in the host %s namespace", errUnsupportedDockerGroup, name, ns)
				}
			}
			return p.alive()
		}
	}
	return fmt.Errorf("%w: %s is not running as root", errUnsupportedDockerGroup, name)
}

func (p *dockerProcess) isProxy() (bool, error) {
	exe, err := os.Readlink(p.file("exe"))
	return filepath.Base(strings.TrimSuffix(exe, " (deleted)")) == "docker-proxy", err
}

func (p *dockerProcess) checkNonProxyListeners(ctx context.Context, dockerd bool) error {
	return p.sockets(ctx, func(fd int) error {
		b, listening, err := proxySocket(fd)
		if err != nil || !listening || (dockerd && b.Protocol != "tcp") {
			return err
		}
		return fmt.Errorf("%w: a non-proxy process owns a %s listener at %s",
			errUnsupportedDockerGroup, b.Protocol, netip.AddrPortFrom(b.Address, uint16(b.Port)))
	})
}

func verifyDockerServiceMember(ctx context.Context, pid int) error {
	p, err := openDockerProcess(pid)
	if processGone(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer p.close()
	isProxy, err := p.isProxy()
	if err == nil {
		if isProxy {
			err = p.verify(dockerServiceGroup, "docker-proxy")
		} else if err = p.inGroup(dockerServiceGroup); err == nil {
			// A custom proxy or other host listener must not silently be covered
			// by the cgroup-wide rule.
			err = p.checkNonProxyListeners(ctx, false)
		}
	}
	if err != nil && errors.Is(p.alive(), unix.ESRCH) {
		return nil
	}
	return err
}

func processGone(err error) bool {
	return errors.Is(err, unix.ESRCH) || errors.Is(err, os.ErrNotExist)
}

func openDockerProxy(pid int, group string) (_ *dockerProcess, invocation proxyInvocation, err error) {
	p, err := openDockerProcess(pid)
	if processGone(err) {
		return nil, proxyInvocation{}, nil
	}
	if err != nil {
		return nil, proxyInvocation{}, err
	}
	isProxy, err := p.isProxy()
	if err != nil || !isProxy {
		if err != nil && errors.Is(p.alive(), unix.ESRCH) {
			err = nil
		}
		p.close()
		return nil, proxyInvocation{}, err
	}
	if err = p.verify(group, "docker-proxy"); err == nil {
		var args []byte
		args, err = os.ReadFile(p.file("cmdline"))
		if err == nil {
			invocation, err = parseProxyArgs(string(args))
			if err != nil {
				err = fmt.Errorf("%w: %s", errUnsupportedDockerGroup, err)
			}
		}
	}
	if err != nil {
		gone := errors.Is(p.alive(), unix.ESRCH)
		p.close()
		if gone {
			return nil, proxyInvocation{}, nil
		}
		return nil, proxyInvocation{}, fmt.Errorf("verify docker-proxy PID %d: %w", pid, err)
	}
	return p, invocation, nil
}

func parseProxyArgs(cmdline string) (proxyInvocation, error) {
	argv := strings.Split(cmdline, "\x00")
	invalid := errors.New("unrecognized docker-proxy arguments")
	if len(argv) < 2 || argv[len(argv)-1] != "" || filepath.Base(argv[0]) != "docker-proxy" {
		return proxyInvocation{}, invalid
	}
	argv = argv[1 : len(argv)-1]
	// The stock launcher uses paired flags and optionally passes a bound fd.
	if len(argv) == 11 && argv[10] == "-use-listen-fd" {
		argv = argv[:10]
	}
	if len(argv) != 10 {
		return proxyInvocation{}, invalid
	}
	var b proxyInvocation
	var err error
	for i := 0; i < len(argv); i += 2 {
		key, value := argv[i], argv[i+1]
		switch {
		case key == "-proto" && b.Protocol == "":
			b.Protocol = value
		case key == "-host-ip" && !b.Address.IsValid():
			b.Address, err = netip.ParseAddr(value)
		case key == "-host-port" && b.Port == 0:
			b.Port, err = parseProxyPort(value)
		case key == "-container-ip" && !b.destination.IsValid():
			b.destination, err = netip.ParseAddr(value)
		case key == "-container-port" && b.ContainerPort == 0:
			b.ContainerPort, err = parseProxyPort(value)
		default:
			return proxyInvocation{}, invalid
		}
		if err != nil {
			return proxyInvocation{}, invalid
		}
	}
	if !b.validTuple() || !validProxyAddress(b.destination) || b.destination.IsUnspecified() {
		return proxyInvocation{}, invalid
	}
	return b, nil
}

func parseProxyPort(value string) (int, error) {
	port, err := strconv.Atoi(value)
	if err != nil || port <= 0 || port > 65535 || strconv.Itoa(port) != value {
		return 0, errors.New("invalid Docker proxy port")
	}
	return port, nil
}

func validProxyAddress(addr netip.Addr) bool {
	return addr.IsValid() && addr.Zone() == "" && !addr.Is4In6()
}

func (b ProxyBinding) validTuple() bool {
	return validProxyAddress(b.Address) && b.Port > 0 && b.Port <= 65535 && b.ContainerPort > 0 && b.ContainerPort <= 65535 &&
		(b.Protocol == "tcp" || b.Protocol == "udp")
}

func (b ProxyBinding) sameHost(other ProxyBinding) bool {
	return b.Address == other.Address && b.Port == other.Port && b.Protocol == other.Protocol
}

func (p *dockerProcess) sockets(ctx context.Context, visit func(int) error) error {
	entries, err := os.ReadDir(p.file("fd"))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		target, err := os.Readlink(p.file("fd/" + entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !strings.HasPrefix(target, "socket:[") {
			continue
		}
		remote, err := strconv.Atoi(entry.Name())
		if err != nil {
			return err
		}
		fd, err := unix.PidfdGetfd(p.pidfd, remote, 0)
		if errors.Is(err, unix.EBADF) {
			continue // This fd closed after enumeration.
		}
		if err != nil {
			return fmt.Errorf("duplicate Docker socket via pidfd: %w", err)
		}
		err = visit(fd)
		unix.Close(fd)
		if err != nil {
			return err
		}
	}
	return p.alive()
}

func (p *dockerProcess) listener(ctx context.Context, binding ProxyBinding) (int, error) {
	listener := -1
	var cookie uint64
	err := p.sockets(ctx, func(fd int) error {
		b, listening, err := proxySocket(fd)
		if err != nil || !listening || !b.sameHost(binding) {
			return err
		}
		if b.Address.Is6() && b.Address.IsUnspecified() {
			v6only, err := unix.GetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY)
			if err != nil {
				return err
			}
			if v6only != 1 {
				return errors.New("Docker proxy listener also accepts IPv4 on an IPv6 mapping")
			}
		}
		id, err := unix.GetsockoptUint64(fd, unix.SOL_SOCKET, unix.SO_COOKIE)
		if err != nil {
			return err
		}
		if listener >= 0 {
			if cookie != id {
				return errors.New("multiple sockets match the Docker proxy mapping")
			}
			return nil
		}
		listener, err = unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
		cookie = id
		return err
	})
	if err != nil {
		if listener >= 0 {
			unix.Close(listener)
		}
		return -1, err
	}
	if listener < 0 {
		return -1, errors.New("no socket matches the Docker proxy mapping")
	}
	return listener, nil
}

// proxySocket returns the local endpoint even for accepted TCP sockets, but
// only bound UDP and listening TCP sockets can be newly approved.
func proxySocket(fd int) (ProxyBinding, bool, error) {
	var b ProxyBinding
	domain, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_DOMAIN)
	if errors.Is(err, unix.ENOTSOCK) {
		return b, false, nil // The process reused an enumerated fd number.
	}
	if err != nil || (domain != unix.AF_INET && domain != unix.AF_INET6) {
		return b, false, err
	}
	sa, err := unix.Getsockname(fd)
	if err != nil {
		return b, false, err
	}
	switch sa := sa.(type) {
	case *unix.SockaddrInet4:
		b.Address, b.Port = netip.AddrFrom4(sa.Addr), sa.Port
	case *unix.SockaddrInet6:
		b.Address, b.Port = netip.AddrFrom16(sa.Addr), sa.Port
		if sa.ZoneId != 0 {
			b.Address = b.Address.WithZone(strconv.FormatUint(uint64(sa.ZoneId), 10))
		}
	default:
		return b, false, nil
	}
	if b.Port == 0 {
		return b, false, nil
	}
	proto, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PROTOCOL)
	if err != nil {
		return b, false, err
	}
	switch proto {
	case unix.IPPROTO_TCP:
		b.Protocol = "tcp"
		listening, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
		return b, listening == 1, err
	case unix.IPPROTO_UDP:
		b.Protocol = "udp"
		_, err := unix.Getpeername(fd)
		if errors.Is(err, unix.ENOTCONN) {
			return b, true, nil
		}
		return b, false, err
	default:
		return b, false, nil
	}
}
