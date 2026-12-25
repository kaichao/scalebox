package backend

import "testing"

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"d00":               "d00",
		"--time=3-00:00:00": "--time=3-00:00:00",
		"a b":               "'a b'",
		"a'b":               `'a'\''b'`,
		"":                  "''",
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}
