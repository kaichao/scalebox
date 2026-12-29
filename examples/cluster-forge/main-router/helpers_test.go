package main

import "testing"

func TestParseGroupsHeader(t *testing.T) {
	prefix, from, to, size, err := parseGroupsHeader("d:0:2:24")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if prefix != "d" || from != 0 || to != 2 || size != 24 {
		t.Fatalf("got %s %d %d %d", prefix, from, to, size)
	}
	for _, bad := range []string{"d:0:2", "d:2:1:24", "d:0:2:0", "", "d:x:2:4"} {
		if _, _, _, _, err := parseGroupsHeader(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestParseRenewHostname(t *testing.T) {
	got, err := parseRenewHostname("host-renew_d00-01.p419-261224120000", "")
	if err != nil || got != "d00-01.p419" {
		t.Fatalf("got %q err=%v", got, err)
	}
	got, err = parseRenewHostname("ignored", "d00-01.p419")
	if err != nil || got != "d00-01.p419" {
		t.Fatalf("got %q err=%v", got, err)
	}
	if _, err := parseRenewHostname("bad-body", ""); err == nil {
		t.Error("expected error for bad body")
	}
}

func TestParseAllocateBody(t *testing.T) {
	got, err := parseAllocateBody("group-allocate_d-261224120000")
	if err != nil || got != "d" {
		t.Fatalf("got %q err=%v", got, err)
	}
	// docs form with hyphen
	got, err = parseAllocateBody("group-allocate-d-261224120000")
	if err != nil || got != "d" {
		t.Fatalf("got %q err=%v", got, err)
	}
}

func TestHostnameHelpers(t *testing.T) {
	if got := formatGroupName("d", 3, 2); got != "d03" {
		t.Errorf("formatGroupName = %q", got)
	}
	if got := shortHostname("d00-01.p419"); got != "d00-01" {
		t.Errorf("shortHostname = %q", got)
	}
	if got := fullHostname("d00-01", "p419"); got != "d00-01.p419" {
		t.Errorf("fullHostname = %q", got)
	}
	if got := fullHostname("d00-01.p419", "p419"); got != "d00-01.p419" {
		t.Errorf("fullHostname = %q", got)
	}
}

func TestBoolDefault(t *testing.T) {
	cases := []struct {
		in       string
		fallback bool
		want     bool
	}{
		{"", true, true},
		{"", false, false},
		{"true", false, true},
		{"false", true, false},
		{"yes", false, true},
		{"no", true, false},
		{"bogus", true, true},
	}
	for _, c := range cases {
		if got := boolDefault(c.in, c.fallback); got != c.want {
			t.Errorf("boolDefault(%q, %v) = %v, want %v", c.in, c.fallback, got, c.want)
		}
	}
}
