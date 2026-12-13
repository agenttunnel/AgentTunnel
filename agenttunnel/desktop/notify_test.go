package main

import "testing"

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
