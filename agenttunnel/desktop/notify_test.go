package main

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

func TestBadgeLabel(t *testing.T) {
	for _, c := range []struct {
		count   int
		working bool
		want    string
	}{
		{0, false, ""},
		{0, true, workingBadge},
		{3, false, "3"},
		{3, true, "3"},
	} {
		if got := badgeLabel(c.count, c.working); got != c.want {
			t.Errorf("badgeLabel(%d, %v) = %q, want %q", c.count, c.working, got, c.want)
		}
	}
}

func TestAttentionCategory(t *testing.T) {
	for _, c := range []struct {
		kind string
		want string
	}{
		{"question", questionCategory},
		{"finished", turnCategory},
		{"", ""},
		{"other", ""},
	} {
		if got := attentionCategory(c.kind); got != c.want {
			t.Errorf("attentionCategory(%q) = %q, want %q", c.kind, got, c.want)
		}
	}
}

func TestIsDefaultAction(t *testing.T) {
	defaults := []string{"", notifications.DefaultActionIdentifier}
	for _, id := range defaults {
		if !isDefaultAction(id) {
			t.Errorf("isDefaultAction(%q) = false, want true", id)
		}
	}
	if isDefaultAction("answer") || isDefaultAction("seen") {
		t.Error("a category action must not read as the notification body's click")
	}
}
