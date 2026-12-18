package docker

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// The spec's per-Size tables, written out again here as the source of
// truth the container is checked against.
var (
	sizeLimits = map[domain.Size]struct {
		nanoCPUs, memory int64
	}{
		domain.SizeSmall:   {5e8, 256 << 20},
		domain.SizeMedium:  {1e9, 512 << 20},
		domain.SizeLarge:   {1e9, 1 << 30},
		domain.SizeXLarge:  {2e9, 2 << 30},
		domain.Size2XLarge: {2e9, 4 << 30},
	}
	// Each PostgreSQL setting as SHOW prints it, and /dev/shm in bytes
	// (0: Docker's default).
	postgresSizes = map[domain.Size]struct {
		settings map[string]string
		shm      int64
	}{
		domain.SizeSmall:   {pgSettings("40MB", "128MB", "30", "4MB", "16MB", "8MB", "0", "0"), 0},
		domain.SizeMedium:  {pgSettings("80MB", "256MB", "50", "5MB", "32MB", "16MB", "0", "0"), 0},
		domain.SizeLarge:   {pgSettings("256MB", "768MB", "100", "5MB", "64MB", "32MB", "0", "0"), 0},
		domain.SizeXLarge:  {pgSettings("512MB", "1536MB", "150", "6MB", "128MB", "64MB", "1", "1"), 256 << 20},
		domain.Size2XLarge: {pgSettings("1GB", "3GB", "200", "10MB", "256MB", "128MB", "1", "1"), 512 << 20},
	}
	// Redis's memory and client limits; its other settings are the same at
	// every Size.
	redisSizes = map[domain.Size]struct{ maxMemory, maxClients string }{
		domain.SizeSmall:   {"201326592", "30"},
		domain.SizeMedium:  {"402653184", "50"},
		domain.SizeLarge:   {"805306368", "100"},
		domain.SizeXLarge:  {"1610612736", "150"},
		domain.Size2XLarge: {"3221225472", "200"},
	}
	// Each MariaDB setting in bytes (or a count), as its variable reads.
	mariadbSizes = map[domain.Size]map[string]int64{
		domain.SizeSmall:   mariadbSettings(64<<20, 30, 8<<20, 1<<20, 4<<20, 4<<20, 512<<10),
		domain.SizeMedium:  mariadbSettings(160<<20, 50, 16<<20, 1<<20, 8<<20, 8<<20, 1<<20),
		domain.SizeLarge:   mariadbSettings(384<<20, 100, 32<<20, 8<<20, 16<<20, 8<<20, 1<<20),
		domain.SizeXLarge:  mariadbSettings(896<<20, 150, 64<<20, 16<<20, 16<<20, 8<<20, 1<<20),
		domain.Size2XLarge: mariadbSettings(2048<<20, 200, 128<<20, 16<<20, 16<<20, 8<<20, 1<<20),
	}
)

func pgSettings(sharedBuffers, effectiveCache, connections, workMem, maintenanceMem, autovacuumMem, gather, maintenanceWorkers string) map[string]string {
	return map[string]string{
		"shared_buffers": sharedBuffers, "effective_cache_size": effectiveCache, "max_connections": connections, "work_mem": workMem,
		"maintenance_work_mem": maintenanceMem, "autovacuum_work_mem": autovacuumMem,
		"max_parallel_workers_per_gather": gather, "max_parallel_maintenance_workers": maintenanceWorkers,
	}
}

func mariadbSettings(bufferPool, connections, ariaCache, keyBuffer, logBuffer, tmpTable, sortBuffer int64) map[string]int64 {
	return map[string]int64{
		"innodb_buffer_pool_size": bufferPool, "max_connections": connections, "aria_pagecache_buffer_size": ariaCache,
		"key_buffer_size": keyBuffer, "innodb_log_buffer_size": logBuffer,
		"tmp_memory_table_size": tmpTable, "max_heap_table_size": tmpTable, "sort_buffer_size": sortBuffer,
	}
}

// Against the Docker on this machine, when there is one: every engine
// gets healthy within the Size's limits, with no swap, runs with the
// spec's settings, and stays up. The versions the other adapter tests run
// do so at every Size; every other supported version at Small, which
// keeps the run near a minute.
func TestEveryEngineAtEverySizeGetsHealthyWithTheSizesLimitsAndSettings(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	// One Project for them all: each Project takes two of Docker's networks.
	r, project := New(), "test-"+domain.NewID()
	ensureNetworks(t, r, service.DatabaseContainer(domain.Database{ProjectID: project, Engine: domain.EnginePostgreSQL}))
	everySize := map[string]bool{"17": true, "18": true, "10.11": true, "13.1": true, "8.12": true}
	for engine, versions := range domain.DatabaseVersions {
		for _, version := range versions {
			for size, limits := range sizeLimits {
				if !everySize[version] && size != domain.SizeSmall {
					continue
				}
				t.Run(fmt.Sprintf("%s %s %s", engine, version, size), func(t *testing.T) {
					t.Parallel()
					db := domain.Database{ID: domain.NewID(), ProjectID: project, Name: "main", Engine: engine, Version: version, Size: size,
						Username: "shop", DatabaseName: "shop", Password: "Secret123abc", RootPassword: "Root123abc"}
					if engine == domain.EngineRedis {
						persistence := true
						db.Persistence = &persistence
					}
					spec := service.DatabaseContainer(db)
					cleanup := context.WithoutCancel(t.Context())
					t.Cleanup(func() {
						_ = r.Remove(cleanup, spec.Name)
						_ = r.RemoveVolume(cleanup, spec.Mounts[0].Volume)
					})
					startHealthy(t, r, db)

					wantShm := int64(64 << 20)
					if engine == domain.EnginePostgreSQL && postgresSizes[size].shm != 0 {
						wantShm = postgresSizes[size].shm
					}
					want := fmt.Sprintf("%d %d %d %d", limits.nanoCPUs, limits.memory, limits.memory, wantShm)
					if out, _ := exec.Command("docker", "inspect", "--format", "{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}} {{.HostConfig.MemorySwap}} {{.HostConfig.ShmSize}}", spec.Name).Output(); strings.TrimSpace(string(out)) != want {
						t.Errorf("CPUs, memory, memory+swap and shm = %q, want %s", out, want)
					}

					got := map[string]string{}
					var query []string
					switch engine {
					case domain.EnginePostgreSQL:
						for name := range postgresSizes[size].settings {
							query = append(query, fmt.Sprintf("SELECT '%s', current_setting('%s')", name, name))
						}
						code, out, err := r.Exec(t.Context(), spec.Name, []string{"psql", "-U", "shop", "-d", "shop", "-tAF", " ", "-c", strings.Join(query, " UNION ALL ")})
						if err != nil || code != 0 {
							t.Fatalf("psql = %d %q, %v", code, out, err)
						}
						readSettings(got, out)
						for name, value := range postgresSizes[size].settings {
							if got[name] != value {
								t.Errorf("%s = %q, want %q", name, got[name], value)
							}
						}
					case domain.EngineRedis:
						want := map[string]string{"maxmemory": redisSizes[size].maxMemory, "maxclients": redisSizes[size].maxClients,
							"maxmemory-policy": "noeviction", "appendonly": "yes", "appendfsync": "everysec", "save": ""}
						for name, value := range want {
							code, out, err := r.Exec(t.Context(), spec.Name, []string{"redis-cli", "--no-auth-warning", "-a", "Secret123abc", "CONFIG", "GET", name})
							if err != nil || code != 0 || strings.TrimSpace(out) != strings.TrimSpace(name+"\n"+value) {
								t.Errorf("CONFIG GET %s = %d %q, %v; want %q", name, code, out, err, value)
							}
						}
					case domain.EngineMariaDB:
						for name := range mariadbSizes[size] {
							query = append(query, fmt.Sprintf("SELECT '%s', @@%s", name, name))
						}
						code, out, err := r.Exec(t.Context(), spec.Name, []string{"mariadb", "-uroot", "-pRoot123abc", "-NBe", strings.Join(query, " UNION ALL ")})
						if err != nil || code != 0 {
							t.Fatalf("mariadb = %d %q, %v", code, out, err)
						}
						readSettings(got, out)
						for name, value := range mariadbSizes[size] {
							if got[name] != strconv.FormatInt(value, 10) {
								t.Errorf("%s = %q, want %d", name, got[name], value)
							}
						}
					}

					// Still up a few seconds on: not killed for its memory.
					time.Sleep(5 * time.Second)
					if running, err := r.Running(t.Context(), spec.Name); err != nil || !running {
						logs, _ := r.Logs(t.Context(), spec.Name, 20)
						t.Errorf("Running 5s after healthy = %v, %v; want true. Logs:\n%s", running, err, logs)
					}
					if out, _ := exec.Command("docker", "inspect", "--format", "{{.RestartCount}} {{.State.OOMKilled}}", spec.Name).Output(); strings.TrimSpace(string(out)) != "0 false" {
						t.Errorf("restarts and OOM kill = %q, want 0 false", out)
					}
				})
			}
		}
	}
}

// readSettings adds each "name value" line of out to got.
func readSettings(got map[string]string, out string) {
	for line := range strings.Lines(out) {
		if name, value, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			got[name] = strings.TrimSpace(value)
		} else if name, value, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
			got[name] = strings.TrimSpace(value)
		}
	}
}

func TestNodeTotalsAreDockersCPUsAndMemory(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	cpus, memory, err := New().NodeTotals(t.Context())
	if err != nil || cpus < 1 || memory < 64<<20 {
		t.Errorf("NodeTotals = %d, %d, %v; want at least a CPU and 64 MB", cpus, memory, err)
	}
}
