package service

import (
	"context"
	"errors"
	"fmt"
)

// InspectVolumeRestore reads the target without touching storage or writers.
func (a *AppNodes) InspectVolumeRestore(ctx context.Context, nodeID, containerID string) (VolumeRestoreNodeState, error) {
	node, docker, err := a.Docker(ctx, nodeID)
	if err != nil {
		return VolumeRestoreNodeState{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	if docker.RestoreSpace == nil || (containerID != "" && docker.RestoreContainer == nil) {
		return VolumeRestoreNodeState{}, errors.New("the target App Node cannot inspect Volume Restore capacity and mounts")
	}
	space, err := docker.RestoreSpace(ctx)
	if err != nil {
		return VolumeRestoreNodeState{}, fmt.Errorf("read Volume storage on %s: %w", node.Name, err)
	}
	state := VolumeRestoreNodeState{NodeName: node.Name, Space: space}
	if containerID != "" {
		state.VolumeRestoreContainer, err = docker.RestoreContainer(ctx, containerID)
		if err != nil {
			return VolumeRestoreNodeState{}, fmt.Errorf("read the App container's Volume mounts: %w", err)
		}
	}
	return state, nil
}

// ReadVolumeRestoreSpace asks an added App Node for its current Volume capacity
// through the existing authenticated Node reading.
func (s *NodeService) ReadVolumeRestoreSpace(ctx context.Context, nodeID string) (VolumeRestoreSpace, error) {
	reading, err := s.Read(ctx, nodeID)
	if err != nil {
		return VolumeRestoreSpace{}, err
	}
	if reading.RestoreSpace == nil {
		return VolumeRestoreSpace{}, errors.New("the Node agent did not report Volume storage capacity")
	}
	return *reading.RestoreSpace, nil
}
