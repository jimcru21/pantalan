package service_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestVolumeBackupNodeLinkStreamsStagingAndReportsAnInterruptedRead(t *testing.T) {
	const app, id = "app", "capture"
	firstRead := make(chan struct{})
	node := &backupCaptureNode{}
	node.open = func(ctx context.Context, gotApp, gotID string) (io.ReadCloser, error) {
		if gotApp != app || gotID != id {
			return nil, errors.New("wrong capture identity")
		}
		r, w := io.Pipe()
		go func() {
			defer w.Close()
			if _, err := io.WriteString(w, strings.Repeat("x", 64<<10)); err != nil {
				return
			}
			select {
			case <-firstRead:
				_ = w.CloseWithError(errors.New("staging read interrupted"))
			case <-ctx.Done():
			}
		}()
		return r, nil
	}
	discarded := make(chan [2]string, 1)
	node.discard = func(_ context.Context, app, id string) error {
		discarded <- [2]string{app, id}
		return nil
	}
	link := captureLink(t, node)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r, err := link.OpenVolumeCapture(ctx, app, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	buf := make([]byte, 4096)
	if _, err := io.ReadFull(r, buf); err != nil || string(buf) != strings.Repeat("x", len(buf)) {
		t.Fatalf("stream did not deliver ciphertext before the Node finished reading: %v", err)
	}
	close(firstRead)
	if _, err := io.Copy(io.Discard, r); err == nil {
		t.Fatal("an interrupted Node stream looked complete")
	}
	if err := link.DiscardVolumeCapture(ctx, app, id); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-discarded:
		if got != [2]string{app, id} {
			t.Fatalf("discarded wrong artifact: %v", got)
		}
	default:
		t.Fatal("discard did not reach the Node")
	}
}
