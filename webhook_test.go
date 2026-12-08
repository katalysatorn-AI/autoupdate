package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebhookPostsJSON(t *testing.T) {
	var got Event
	var ctype string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctype = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	e := newEvent(EventRolledBack, "app", ref, "sha256:old", "sha256:new", errors.New("new container is unhealthy"))
	if err := (Webhook{URL: srv.URL}).Send(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if ctype != "application/json" || got.Event != EventRolledBack || got.Container != "app" || got.Error != "new container is unhealthy" {
		t.Fatalf("got %+v (%s)", got, ctype)
	}
	if !strings.Contains(got.Text, "app") || !strings.Contains(got.Text, "unhealthy") {
		t.Fatalf("text %q", got.Text)
	}
}

func TestWebhookErrorsHideURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	url := srv.URL + "/hooks/secret-token"
	e := newEvent(EventUpdated, "app", ref, "sha256:old", "sha256:new", nil)
	err := (Webhook{URL: url}).Send(context.Background(), e)
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("want HTTP 403 error, got %v", err)
	}
	srv.Close() // now unreachable
	err = (Webhook{URL: url}).Send(context.Background(), e)
	if err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("error leaks URL or is nil: %v", err)
	}
}
