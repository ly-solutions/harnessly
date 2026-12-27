package textcut

import "testing"

func TestCutsBetweenLetters(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		head string
		tail string
	}{
		{"abc", 5, "abc", "abc"},
		{"abcd", 2, "ab", "cd"},
		{"щука", 3, "щ", "а"},
		{"щука", 4, "щу", "ка"},
		{"日本", 2, "", ""},
		{"abc", 0, "", ""},
	} {
		if got := Bytes(c.in, c.n); got != c.head {
			t.Errorf("Bytes(%q, %d) = %q, want %q", c.in, c.n, got, c.head)
		}
		if got := Tail(c.in, c.n); got != c.tail {
			t.Errorf("Tail(%q, %d) = %q, want %q", c.in, c.n, got, c.tail)
		}
	}
}
