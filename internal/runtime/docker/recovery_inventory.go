package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/execx"
)

// RecoveryInventory lists running and stopped workloads without inspecting
// their environment or looking inside any volume.
func (r *Runtime) RecoveryInventory(ctx context.Context) (domain.RecoveryInventory, error) {
	format := fmt.Sprintf(`{"id":{{json .ID}},"name":{{json .Names}},"state":{{json .State}},"app_id":{{json (.Label %q)}},"deployment_id":{{json (.Label %q)}},"database_id":{{json (.Label %q)}},"project":{{json (.Label %q)}},"labels":{{json .Labels}}}`,
		domain.AppLabel, domain.DeploymentLabel, domain.DatabaseLabel, domain.ProjectLabel)
	out, err := execx.Output(r.command(ctx, "ps", "--all", "--no-trunc", "--format", format))
	if err != nil {
		return domain.RecoveryInventory{}, err
	}
	inventory := domain.RecoveryInventory{Containers: []domain.RecoveryContainer{}, Volumes: []string{}}
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		var c struct {
			domain.RecoveryContainer
			Project string `json:"project"`
			Labels  string `json:"labels"`
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			return domain.RecoveryInventory{}, fmt.Errorf("read Docker container inventory: %w", err)
		}
		if recoveryWorkload(c.RecoveryContainer, c.Project, c.Labels) {
			inventory.Containers = append(inventory.Containers, c.RecoveryContainer)
		}
	}
	out, err = execx.Output(r.command(ctx, "volume", "ls", "--quiet"))
	if err != nil {
		return domain.RecoveryInventory{}, err
	}
	for name := range strings.FieldsSeq(out) {
		if strings.HasPrefix(name, domain.DatabaseContainerPrefix) ||
			strings.HasPrefix(name, "pantalan-") && strings.Contains(name, "-volume-") {
			inventory.Volumes = append(inventory.Volumes, name)
		}
	}
	slices.SortFunc(inventory.Containers, func(a, b domain.RecoveryContainer) int {
		return strings.Compare(a.ID, b.ID)
	})
	slices.Sort(inventory.Volumes)
	return inventory, nil
}

func recoveryWorkload(c domain.RecoveryContainer, project, labels string) bool {
	// Conflicting workload labels always win over an infrastructure name.
	if c.AppID != "" || c.DeploymentID != "" || c.DatabaseID != "" {
		return true
	}
	if project != "" {
		for part := range strings.SplitSeq(labels, ",") {
			key, value, _ := strings.Cut(part, "=")
			switch key {
			case privateRelayLabel, "dev.pantalan.postgresql-relay", "dev.pantalan.mariadb-relay":
				if strings.HasPrefix(c.Name, "pantalan-relay-v2-"+project+"-") {
					return false
				}
			case domain.PgAdminLabel:
				if value == project && c.Name == "pantalan-pgadmin-"+project {
					return false
				}
			case domain.PhpMyAdminLabel:
				if value == project && c.Name == "pantalan-phpmyadmin-"+project {
					return false
				}
			}
		}
	}
	// Include generated names even if labels are absent or inconsistent.
	suffix, pantalan := strings.CutPrefix(c.Name, "pantalan-")
	_, _, workloadName := strings.Cut(suffix, "-")
	return pantalan && workloadName
}
