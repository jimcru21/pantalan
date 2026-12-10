// Package webhook is the service.WebhookSender port over net/http: it
// POSTs a Notification to a Notification Webhook, shaped for Discord,
// Slack or plain JSON by the URL's host.
package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Sender sends with Client, whose Timeout bounds each attempt.
type Sender struct {
	Client *http.Client
}

// Send POSTs n to u once, shaped for u's host. Its error wraps
// service.ErrWebhook and names u's host, never u.
func (s Sender) Send(ctx context.Context, u *url.URL, n domain.Notification) error {
	body, err := json.Marshal(webhookBody(u, n))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: %s: bad request", service.ErrWebhook, u.Host)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := s.Client.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			if uerr.Timeout() {
				return fmt.Errorf("%w: %s didn't answer in time", service.ErrWebhook, u.Host)
			}
			err = uerr.Err // without the URL
		}
		return fmt.Errorf("%w: can't reach %s: %v", service.ErrWebhook, u.Host, err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("%w: %s answered %s", service.ErrWebhook, u.Host, res.Status)
	}
	return nil
}

// discordMax is the most characters a Discord message holds.
const discordMax = 2000

// slackEscape escapes the characters Slack reads as markup.
var slackEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// webhookBody is n as u's host takes it: a Discord message for a Discord
// webhook, a Slack message for a Slack incoming webhook, plain JSON for
// anything else.
func webhookBody(u *url.URL, n domain.Notification) any {
	switch host := u.Hostname(); {
	case (host == "discord.com" || host == "discordapp.com") && strings.HasPrefix(u.Path, "/api/webhooks/"):
		text := n.Message
		if r := []rune(text); len(r) > discordMax {
			text = string(r[:discordMax-1]) + "…"
		}
		// No mentions: an error message saying @everyone mustn't ping.
		return map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}}}
	case host == "hooks.slack.com":
		return map[string]any{"text": slackEscape.Replace(n.Message)}
	default:
		return struct {
			Kind    domain.NotificationKind    `json:"kind"`
			Subject domain.NotificationSubject `json:"subject"`
			Message string                     `json:"message"`
			Time    time.Time                  `json:"time"`
		}{n.Kind, n.Subject, n.Message, n.CreatedAt}
	}
}
