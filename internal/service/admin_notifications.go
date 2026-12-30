package service

import (
	"context"
	"net/url"
	"time"
)

// WatchAdminNotifications invalidates open Dashboard lists for writes from
// either this process or the CLI. Keep this independent of webhook latency.
func (s *NotificationService) WatchAdminNotifications(ctx context.Context) {
	ticks := time.NewTicker(time.Second)
	defer ticks.Stop()
	var last string
	for {
		id, err := s.repo.LatestAdminNotification(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.Error("read latest Admin notification", "err", err)
		}
		if err == nil && id != last {
			last = id
			s.changes.signal()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks.C:
		}
	}
}

// DeliverAdminNotifications owns one durable, at-least-once delivery stream.
// A failed destination delays that message without blocking newer messages.
func (s *NotificationService) DeliverAdminNotifications(ctx context.Context) {
	ticks := time.NewTicker(time.Second)
	defer ticks.Stop()
	for {
		if err := s.deliverAdminNotifications(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("process Admin notification deliveries", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks.C:
		}
	}
}

func (s *NotificationService) deliverAdminNotifications(ctx context.Context) error {
	for ctx.Err() == nil {
		n, raw, err := s.repo.NextAdminWebhookDelivery(ctx, s.now())
		if err != nil || n.ID == "" {
			return err
		}
		var retryAt time.Time
		u, err := url.Parse(raw)
		if err == nil {
			err = s.webhookSender.Send(ctx, u, n)
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.log.Warn("Admin notification delivery failed; will retry", "notification", n.ID)
			retryAt = s.now().Add(time.Minute)
		}
		// An acknowledged HTTP delivery should be removed even during shutdown.
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		err = s.repo.FinishAdminWebhookDelivery(finishCtx, n.ID, retryAt)
		cancel()
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}
