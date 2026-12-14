package domain

import "testing"

func TestNewerRelease(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v1.3.0", "v1.2.0", true},
		{"v1.10.0", "v1.9.0", true},
		{"v2.0.0", "v1.99.99", true},
		{"v1.2.1", "v1.2.0", true},
		{"v1.2.0", "v1.2.0", false},
		{"v1.2.0", "v1.3.0", false},
		{"v1.9.0", "v1.10.0", false},
		{"v99999999999999999999.0.0", "v1.0.0", true},
		{"v1.3.0", "(devel)", false},
		{"v1.3.0-rc.1", "v1.2.0", false},
		{"1.3.0", "v1.2.0", false},
	} {
		if got := NewerRelease(c.a, c.b); got != c.want {
			t.Errorf("NewerRelease(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
