package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Event kinds sent to Updater.Notify.
const (
	EventUpdated    = "updated"     // the new container is up; the old one is gone
	EventRolledBack = "rolled_back" // the new container did not come up; the old one runs again
	EventFailed     = "failed"      // the update failed and the old container may not be running
	EventRecreated  = "recreated"   // recreated on the same image to rejoin the network of an updated container
)

// Event describes one update attempt that changed (or tried to change) a
// container.
type Event struct {
	Event     string    `json:"event"`
	Container string    `json:"container"`
	Image     string    `json:"image"`
	From      string    `json:"from"`            // old image ID
	To        string    `json:"to"`              // new image ID
	Error     string    `json:"error,omitempty"` // why it rolled back or failed
	Time      time.Time `json:"time"`
	// Text is a one-line summary. Slack- and Mattermost-style incoming
	// webhooks show it as the message, so they work without a relay.
	Text string `json:"text"`
}

func newEvent(kind, container, image, from, to string, cause error) Event {
	e := Event{Event: kind, Container: container, Image: image, From: short(from), To: short(to), Time: time.Now().UTC()}
	if cause != nil {
		e.Error = cause.Error()
	}
	switch kind {
	case EventUpdated:
		e.Text = fmt.Sprintf("autoupdate: updated %s to %s (%s)", container, image, e.To)
	case EventRecreated:
		e.Text = fmt.Sprintf("autoupdate: recreated %s (%s) to rejoin the network of an updated container", container, image)
	case EventRolledBack:
		e.Text = fmt.Sprintf("autoupdate: updating %s to %s (%s) failed, the old container runs again: %s", container, image, e.To, e.Error)
	default:
		e.Text = fmt.Sprintf("autoupdate: updating %s to %s (%s) failed, check the container: %s", container, image, e.To, e.Error)
	}
	return e
}

// Webhook posts each event as JSON to a URL.
type Webhook struct {
	URL    string
	Client *http.Client
}

// Send posts the event. The URL is left out of errors: it often holds a token.
func (w Webhook) Send(ctx context.Context, e Event) error {
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("webhook request: invalid URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "autoupdate/"+version)
	client := w.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("webhook post failed: %w", stripURL(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// stripURL drops the URL from a *url.Error, keeping the cause.
func stripURL(err error) error {
	if u, ok := err.(interface{ Unwrap() error }); ok {
		if inner := u.Unwrap(); inner != nil {
			return inner
		}
	}
	return err
}
