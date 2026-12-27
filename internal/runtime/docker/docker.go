// Package docker runs App and Database containers through the docker CLI.
//
// The CLI keeps the binary dependency-free and matches what an operator would
// type when debugging. Container lifecycle stays here in v1; the Node
// overview's reads (stats, events, disk usage) go through the Engine API in
// internal/nodeinfo instead.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/execx"
	"github.com/pantalan/pantalan/internal/service"
)

type Runtime struct {
	bin string
	// host is the Docker daemon's address; "" is the docker CLI's default.
	host string
	// pulling, of one, is filled from a pull to its untag, so one Deployment never
	// untags an image another has pulled but not yet tagged.
	// shortcut: pulls run one at a time, even of different images; lock per image if that gets slow.
	pulling chan struct{}
}

func New() *Runtime { return &Runtime{bin: "docker", pulling: make(chan struct{}, 1)} }

// On runs containers in the Docker served on the unix socket at socket.
func On(socket string) *Runtime {
	return &Runtime{bin: "docker", host: "unix://" + socket, pulling: make(chan struct{}, 1)}
}

// command is the docker CLI running args against r's Docker.
func (r *Runtime) command(ctx context.Context, args ...string) *exec.Cmd {
	if r.host != "" {
		args = append([]string{"--host", r.host}, args...)
	}
	return exec.CommandContext(ctx, r.bin, args...)
}

// SaveImage writes image as docker save does.
func (r *Runtime) SaveImage(ctx context.Context, image string, w io.Writer) error {
	cmd := r.command(ctx, "image", "save", image)
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = w, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker image save %s: %w: %s", image, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func (r *Runtime) RemoveImage(ctx context.Context, image string) error {
	_, err := execx.Output(r.command(ctx, "image", "rm", image))
	return err
}

func (r *Runtime) ImageID(ctx context.Context, ref string) (string, error) {
	out, err := execx.Output(r.command(ctx, "image", "inspect", "--format", "{{.Id}}", ref))
	if err != nil && (strings.Contains(err.Error(), "No such image") || strings.Contains(err.Error(), "No such object")) {
		return "", fmt.Errorf("%w: %v", domain.ErrNotFound, err)
	}
	return strings.TrimSpace(out), err
}

// LoadImage loads the images of archive as docker load does.
func (r *Runtime) LoadImage(ctx context.Context, archive io.Reader) error {
	cmd := r.command(ctx, "image", "load", "--quiet")
	cmd.Stdin = archive
	_, err := execx.Output(cmd)
	return err
}

// Start runs the container with its port, if any, published on an
// ephemeral loopback port, which becomes the proxy's upstream.
func (r *Runtime) Start(ctx context.Context, spec service.ContainerSpec) (service.Container, error) {
	args := []string{
		"run", "--detach",
		"--name", spec.Name,
		"--network", spec.Network,
	}
	if len(spec.Image) == len("sha256:")+64 && strings.HasPrefix(spec.Image, "sha256:") {
		args = append(args, "--pull=never")
	}
	if spec.AutoRemove {
		args = append(args, "--rm")
	} else {
		args = append(args, "--restart", "unless-stopped")
	}
	if spec.Alias != "" {
		args = append(args, "--network-alias", spec.Alias)
	}
	if spec.Port != 0 {
		args = append(args, "--publish", fmt.Sprintf("127.0.0.1::%d", spec.Port))
	}
	if spec.StopTimeout != 0 {
		args = append(args, "--stop-timeout", strconv.Itoa(int(spec.StopTimeout.Seconds())))
	}
	if spec.CPUs != 0 {
		args = append(args, "--cpus", strconv.FormatFloat(spec.CPUs, 'f', -1, 64))
	}
	if spec.Memory != 0 {
		// Swap as large as memory is no swap at all.
		m := strconv.FormatInt(spec.Memory, 10)
		args = append(args, "--memory", m, "--memory-swap", m)
	}
	if spec.Entrypoint != "" {
		args = append(args, "--entrypoint", spec.Entrypoint)
	}
	if spec.ShmSize != 0 {
		args = append(args, "--shm-size", strconv.FormatInt(spec.ShmSize, 10))
	}
	for _, m := range spec.Mounts {
		mount := "type=volume,source=" + m.Volume + ",target=" + m.Path
		if m.NoCopy {
			mount += ",volume-nocopy"
		}
		args = append(args, "--mount", mount)
	}
	for _, k := range slices.Sorted(maps.Keys(spec.Labels)) {
		args = append(args, "--label", k+"="+spec.Labels[k])
	}
	// Only variable names go on the command line; docker copies the values
	// from its own environment, so secrets never appear in `ps` output.
	env := os.Environ()
	for _, k := range slices.Sorted(maps.Keys(spec.Env)) {
		args = append(args, "--env", k)
		env = append(env, k+"="+spec.Env[k])
	}
	args = append(append(args, spec.Image), spec.Args...)

	cmd := r.command(ctx, args...)
	cmd.Env = env
	id, err := execx.Output(cmd)
	if err != nil {
		return service.Container{}, err
	}
	if spec.AlsoNetwork != "" {
		if err := r.Connect(ctx, spec.AlsoNetwork, id, spec.Alias); err != nil {
			if rmErr := r.Remove(context.WithoutCancel(ctx), id); rmErr != nil {
				err = errors.Join(err, rmErr)
			}
			return service.Container{}, fmt.Errorf("join %s: %w", spec.AlsoNetwork, err)
		}
	}
	if spec.Port == 0 {
		return service.Container{ID: id}, nil
	}

	upstream, err := r.Upstream(ctx, id, spec.Port)
	if err != nil {
		if rmErr := r.Remove(context.WithoutCancel(ctx), id); rmErr != nil {
			err = errors.Join(err, rmErr)
		}
		return service.Container{}, err
	}
	return service.Container{ID: id, Upstream: upstream}, nil
}

// ExposedPorts reads the TCP ports the image EXPOSEs.
func (r *Runtime) ExposedPorts(ctx context.Context, image string) ([]int, error) {
	out, err := execx.Output(r.command(ctx, "image", "inspect", "--format", "{{json .Config.ExposedPorts}}", image))
	if err != nil {
		return nil, fmt.Errorf("inspect image: %w", err)
	}
	return exposedPorts(out)
}

// exposedPorts parses an image's Config.ExposedPorts as JSON, such as
// {"8080/tcp":{},"53/udp":{}} or null, into its TCP ports, sorted.
func exposedPorts(config string) ([]int, error) {
	var exposed map[string]struct{}
	if err := json.Unmarshal([]byte(config), &exposed); err != nil {
		return nil, fmt.Errorf("read exposed ports %q: %w", config, err)
	}
	ports := []int{}
	for k := range exposed {
		port, proto, _ := strings.Cut(k, "/")
		if proto != "" && proto != "tcp" {
			continue
		}
		p, err := strconv.Atoi(port)
		if err != nil {
			return nil, fmt.Errorf("read exposed port %q: %w", k, err)
		}
		ports = append(ports, p)
	}
	slices.Sort(ports)
	return ports, nil
}

// Running asks Docker whether the container is running now.
func (r *Runtime) Running(ctx context.Context, containerID string) (bool, error) {
	out, err := r.inspectState(ctx, containerID, "{{.State.Running}}")
	return out == "true", err
}

// CheckStartup rejects a replacement that exited or restarted before cutover.
func (r *Runtime) CheckStartup(ctx context.Context, containerID string) error {
	out, err := r.inspectState(ctx, containerID, "{{.State.Status}} {{.RestartCount}}")
	if err != nil {
		return err
	}
	status, restarts, _ := strings.Cut(out, " ")
	if status == "restarting" || restarts != "0" {
		return errors.New("the replacement container restarted during startup")
	}
	if status != "running" {
		return fmt.Errorf("the replacement container stopped during startup (%s)", status)
	}
	return nil
}

func (r *Runtime) ContainerStatus(ctx context.Context, containerID string) (string, error) {
	return r.inspectState(ctx, containerID, "{{.State.Status}}")
}

func (r *Runtime) ContainerGeneration(ctx context.Context, idOrName string) (string, string, error) {
	out, err := r.inspectState(ctx, idOrName, "{{.Id}} {{.State.StartedAt}}")
	if err != nil {
		return "", "", err
	}
	fields := strings.Fields(out)
	if len(fields) != 2 {
		return "", "", fmt.Errorf("invalid Docker container generation")
	}
	if _, err := time.Parse(time.RFC3339Nano, fields[1]); err != nil {
		return "", "", fmt.Errorf("invalid Docker container start time: %w", err)
	}
	return fields[0], fields[1], nil
}

func (r *Runtime) ContainerImageID(ctx context.Context, containerID string) (string, error) {
	if len(containerID) != 64 { // also accepts a name for callers without a recorded ID
		return r.inspectState(ctx, containerID, "{{.Image}}")
	}
	out, err := r.inspectState(ctx, containerID, "{{.Id}} {{.Image}}")
	if err != nil {
		return "", err
	}
	id, image, ok := strings.Cut(out, " ")
	if !ok || id != containerID {
		return "", fmt.Errorf("container %s: %w", containerID, domain.ErrNotFound)
	}
	return image, nil
}

func (r *Runtime) inspectState(ctx context.Context, containerID, format string) (string, error) {
	out, err := execx.Output(r.command(ctx, "container", "inspect", "--format", format, containerID))
	if err != nil && (strings.Contains(err.Error(), "No such container") || strings.Contains(err.Error(), "No such object")) {
		return "", fmt.Errorf("%w: %v", domain.ErrNotFound, err)
	}
	if err != nil {
		return "", fmt.Errorf("inspect container: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// Upstream asks Docker where the container's port is published now. Docker
// picks a new ephemeral port whenever it restarts the container.
func (r *Runtime) Upstream(ctx context.Context, containerID string, port int) (string, error) {
	out, err := execx.Output(r.command(ctx, "port", containerID, fmt.Sprintf("%d/tcp", port)))
	if err != nil {
		return "", fmt.Errorf("look up published port: %w", err)
	}
	// `docker port` prints one line per address family; the first is IPv4.
	upstream, _, _ := strings.Cut(out, "\n")
	if upstream = strings.TrimSpace(upstream); upstream == "" {
		return "", fmt.Errorf("container %s publishes no %d/tcp", containerID, port)
	}
	return upstream, nil
}

// Exec runs cmd in the container with docker exec, whose exit code is
// cmd's, or Docker's own when it refuses.
func (r *Runtime) Exec(ctx context.Context, containerID string, cmd []string) (int, string, error) {
	out, err := r.command(ctx, append([]string{"exec", containerID}, cmd...)...).CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), string(out), nil
	}
	return 0, string(out), err
}

// ExecStream runs cmd in the container with docker exec and no TTY, so
// its stdout comes apart from its stderr, byte for byte; given a stdin,
// with docker exec -i.
// shortcut: cancelling ctx kills the docker client, not cmd inside the container; use the Engine API's exec if a cut-off dump that runs on bites.
func (r *Runtime) ExecStream(ctx context.Context, containerID string, cmd []string, stdin io.Reader, stdout io.Writer) (int, string, error) {
	args := []string{"exec", containerID}
	if stdin != nil {
		args = []string{"exec", "-i", containerID}
	}
	c := r.command(ctx, append(args, cmd...)...)
	var stderr bytes.Buffer
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, &stderr
	err := c.Run()
	if ctx.Err() != nil {
		return 0, stderr.String(), ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), stderr.String(), nil
	}
	return 0, stderr.String(), err
}

// Logs reads the container's last tail lines, stdout and stderr as they
// came.
func (r *Runtime) Logs(ctx context.Context, containerID string, tail int) (string, error) {
	out, err := r.command(ctx, "logs", "--tail", strconv.Itoa(tail), containerID).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker logs %s: %w: %s", containerID, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// NodeTotals asks Docker for the CPUs and memory of the machine it runs
// on.
func (r *Runtime) NodeTotals(ctx context.Context) (int, int64, error) {
	out, err := execx.Output(r.command(ctx, "info", "--format", "{{.NCPU}} {{.MemTotal}}"))
	if err != nil {
		return 0, 0, fmt.Errorf("docker info: %w", err)
	}
	var cpus int
	var memory int64
	if _, err := fmt.Sscan(out, &cpus, &memory); err != nil {
		return 0, 0, fmt.Errorf("read docker info %q: %w", out, err)
	}
	return cpus, memory, nil
}

// OutOfMemoryKills follows docker events for the oom events of
// containers labelled key.
func (r *Runtime) OutOfMemoryKills(ctx context.Context, key string, report func(value string, at time.Time)) error {
	cmd := r.command(ctx, "events", "--filter", "type=container", "--filter", "event=oom",
		"--filter", "label="+key, "--format", "{{json .}}")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("docker events: %w", err)
	}
	for dec := json.NewDecoder(out); ; {
		var ev struct {
			Actor    struct{ Attributes map[string]string }
			TimeNano int64 `json:"timeNano"`
		}
		if dec.Decode(&ev) != nil {
			break
		}
		report(ev.Actor.Attributes[key], time.Unix(0, ev.TimeNano))
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("docker events: %w: %s", err, strings.TrimSpace(stderr.String()))
}

// Stop stops the container with docker stop, which waits the
// container's own stop timeout; no such container is no error.
func (r *Runtime) Stop(ctx context.Context, containerID string) error {
	_, err := execx.Output(r.command(ctx, "stop", containerID))
	if err != nil && strings.Contains(err.Error(), "No such container") {
		return nil
	}
	return err
}

// Resume restores the normal restart policy (which Volume Restore may have
// disabled) and starts the stopped container again.
func (r *Runtime) Resume(ctx context.Context, containerID string) error {
	if _, err := execx.Output(r.command(ctx, "update", "--restart=unless-stopped", containerID)); err != nil {
		return err
	}
	_, err := execx.Output(r.command(ctx, "start", containerID))
	return err
}

// RemoveVolume removes the named volume; one that isn't there counts as
// removed.
func (r *Runtime) RemoveVolume(ctx context.Context, name string) error {
	_, err := execx.Output(r.command(ctx, "volume", "rm", name))
	if err != nil && strings.Contains(err.Error(), "no such volume") {
		return nil
	}
	return err
}

// VolumeSize reads the volume's size off docker system df, which walks
// every volume, so it takes a second or so. Docker gives it to four
// significant digits.
func (r *Runtime) VolumeSize(ctx context.Context, name string) (int64, error) {
	out, err := execx.Output(r.command(ctx, "system", "df", "--verbose", "--format", "{{json .Volumes}}"))
	if err != nil {
		return 0, err
	}
	var volumes []struct{ Name, Size string }
	if err := json.Unmarshal([]byte(out), &volumes); err != nil {
		return 0, fmt.Errorf("read docker system df: %w", err)
	}
	for _, v := range volumes {
		if v.Name == name {
			return parseSize(v.Size), nil
		}
	}
	return 0, nil
}

// parseSize reads a size as docker system df writes it ("3.656kB",
// decimal units); 0 for one it doesn't give ("N/A").
func parseSize(s string) int64 {
	i := strings.IndexFunc(s, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if i < 0 {
		i = len(s)
	}
	n, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0
	}
	exp := strings.Index("BkMGTP", s[i:min(i+1, len(s))])
	if exp < 0 {
		return 0
	}
	return int64(math.Round(n * math.Pow(1000, float64(exp))))
}

func (r *Runtime) Remove(ctx context.Context, containerID string) error {
	_, err := execx.Output(r.command(ctx, "rm", "--force", containerID))
	return err
}

// RemoveLabelled force-removes the containers labelled key=value, running
// or not, with their anonymous volumes (pgAdmin's image declares one);
// named volumes stay.
func (r *Runtime) RemoveLabelled(ctx context.Context, key, value string) error {
	out, err := execx.Output(r.command(ctx, "ps", "--all", "--quiet", "--no-trunc", "--filter", "label="+key+"="+value))
	if err != nil {
		return fmt.Errorf("list containers: %w", err)
	}
	ids := strings.Fields(out)
	if len(ids) == 0 {
		return nil
	}
	_, err = execx.Output(r.command(ctx, append([]string{"rm", "--force", "--volumes"}, ids...)...))
	return err
}

// EnsureNetwork creates the bridge network name, labelled, unless it
// exists. Docker running out of address pools gets the advice an Admin needs.
func (r *Runtime) EnsureNetwork(ctx context.Context, name string, labels map[string]string) error {
	args := []string{"network", "create"}
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		args = append(args, "--label", k+"="+labels[k])
	}
	_, err := execx.Output(r.command(ctx, append(args, name)...))
	return networkCreateError(err)
}

const noRoomForNetwork = "Docker has no room for another network on this Node. Delete a Project you don't use, or widen `default-address-pools` in Docker's settings."

func networkCreateError(err error) error {
	switch {
	case err == nil, strings.Contains(err.Error(), "already exists"):
		return nil
	// Docker has said each of these when its address pools run out.
	case strings.Contains(err.Error(), "non-overlapping IPv4 address pool"),
		strings.Contains(err.Error(), "fully subnetted"):
		return fmt.Errorf("%s %w", noRoomForNetwork, err)
	}
	return fmt.Errorf("create network: %w", err)
}

// RemoveNetwork removes the network name; one that isn't there counts as removed.
func (r *Runtime) RemoveNetwork(ctx context.Context, name string) error {
	_, err := execx.Output(r.command(ctx, "network", "rm", name))
	if err != nil && strings.Contains(err.Error(), "not found") {
		return nil
	}
	return err
}

func (r *Runtime) SetNetworkAlias(ctx context.Context, network, containerID, alias string) error {
	out, err := execx.Output(r.command(ctx, "container", "inspect", "--format", "{{json .NetworkSettings.Networks}}", containerID))
	if err != nil {
		return err
	}
	var networks map[string]struct{ Aliases []string }
	if err := json.Unmarshal([]byte(out), &networks); err != nil {
		return fmt.Errorf("read container networks: %w", err)
	}
	if current, ok := networks[network]; ok {
		if slices.Contains(current.Aliases, alias) {
			return nil
		}
		if err := r.Disconnect(ctx, network, containerID); err != nil {
			return err
		}
	}
	return r.Connect(ctx, network, containerID, alias)
}

func (r *Runtime) Connect(ctx context.Context, network, containerID, alias string) error {
	_, err := execx.Output(r.command(ctx, "network", "connect", "--alias", alias, network, containerID))
	return err
}

func (r *Runtime) Disconnect(ctx context.Context, network, containerID string) error {
	_, err := execx.Output(r.command(ctx, "network", "disconnect", network, containerID))
	return err
}

// Pull pulls ref, tags it tag, and returns its digest. Every docker
// command it runs gets a Docker config of its own, empty but for login's
// and removed afterwards, so the Node's own config (and any login in it)
// is neither read nor written, and one App's login is never another's.
// With a login, docker login reads the password from stdin, so it is in
// no process's arguments; without one the pull is anonymous. The source reference is untagged at the end, so the
// image is tagged only as tag and RemoveImages of tag's repository frees
// the disk; that also untags the reference if the Node's operator pulled
// it by hand.
func (r *Runtime) Pull(ctx context.Context, ref string, login service.RegistryLogin, tag string, logs io.Writer) (string, error) {
	config, err := os.MkdirTemp("", "pantalan-docker-config-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(config)
	docker := func(args ...string) *exec.Cmd {
		return r.command(ctx, append([]string{"--config", config}, args...)...)
	}

	select {
	case r.pulling <- struct{}{}:
		defer func() { <-r.pulling }()
	case <-ctx.Done(): // its Deployment was cancelled, or ran out of time
		return "", ctx.Err()
	}
	out := &lockedWriter{w: logs} // stdout and stderr are copied to it from two goroutines
	if login.Username != "" {
		args := []string{"login", "--username", login.Username, "--password-stdin"}
		if host := domain.ImageRegistry(ref); host != "" {
			args = slices.Insert(args, 1, host)
		}
		cmd := docker(args...)
		cmd.Stdin = strings.NewReader(login.Password)
		if err := runLogged(cmd, out); err != nil {
			return "", fmt.Errorf("docker login: %w", err)
		}
	}
	if err := runLogged(docker("pull", ref), out); err != nil {
		return "", fmt.Errorf("docker pull %s: %w", ref, err)
	}
	// The repo digest, not the image ID: on the classic image store the ID is the config's digest.
	repoDigest, err := execx.Output(docker("image", "inspect", "--format", "{{index .RepoDigests 0}}", ref))
	if err != nil {
		return "", fmt.Errorf("read the digest of %s: %w", ref, err)
	}
	_, digest, ok := strings.Cut(repoDigest, "@")
	if !ok || digest == "" {
		return "", fmt.Errorf("docker named no digest for %s: %q", ref, repoDigest)
	}
	if _, err := execx.Output(docker("tag", ref, tag)); err != nil {
		return "", err
	}
	if _, err := execx.Output(docker("image", "rm", ref)); err != nil && !strings.Contains(err.Error(), "No such image") {
		return "", fmt.Errorf("untag %s: %w", ref, err)
	}
	return digest, nil
}

// runLogged runs cmd with its output copied to out, and on failure returns
// what it wrote to stderr: the registry's message.
func runLogged(cmd *exec.Cmd, out io.Writer) error {
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, io.MultiWriter(out, &stderr)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// RemoveImages removes repository's tags by name, so an image that is
// also tagged as something else keeps that tag.
func (r *Runtime) RemoveImages(ctx context.Context, repository string) error {
	out, err := execx.Output(r.command(ctx, "image", "ls", "--filter", "reference="+repository, "--format", "{{.Repository}}:{{.Tag}}"))
	if err != nil {
		return fmt.Errorf("list images: %w", err)
	}
	tags := strings.Fields(out)
	if len(tags) == 0 {
		return nil
	}
	_, err = execx.Output(r.command(ctx, append([]string{"image", "rm"}, tags...)...))
	return err
}
