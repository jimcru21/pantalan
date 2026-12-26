package service

import "context"

func (n localNode) VolumeSet(ctx context.Context, req VolumeSetRequest, archive VolumeRestoreArchive) (VolumeSetReply, error) {
	if n.volumeSets == nil {
		return VolumeSetReply{}, ErrNotConnected
	}
	return n.volumeSets.VolumeSet(ctx, req, archive)
}

func (n linkNode) VolumeSet(ctx context.Context, req VolumeSetRequest, archive VolumeRestoreArchive) (VolumeSetReply, error) {
	link, err := n.link()
	if err != nil {
		return VolumeSetReply{}, err
	}
	restore, ok := link.(VolumeSetNode)
	if !ok {
		return VolumeSetReply{}, ErrNotConnected
	}
	return restore.VolumeSet(ctx, req, archive)
}
