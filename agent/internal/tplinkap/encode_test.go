package tplinkap

import "testing"

// Values below were cross-checked against the transform the firmware bundle runs
// in the browser, so a refactor cannot silently change the login payload.
func TestEncodeLoginPassword(t *testing.T) {
	if got := len(loginCharTable); got != 255 {
		t.Fatalf("character table length = %d, want 255", got)
	}
	cases := map[string]string{
		"":          "tyWcQbhc9TefbwK",
		"abcd":      "W74zQbhc9TefbwK",
		"Test1234!": "z7VtrnYHVTefbwK",
		"p@ss w0rd": "xlVQxQMx7TefbwK",
	}
	for pwd, want := range cases {
		if got := encodeLoginPassword(pwd); got != want {
			t.Errorf("encodeLoginPassword(%q) = %q, want %q", pwd, got, want)
		}
	}
}

func TestEncodeLoginPasswordIsStableLength(t *testing.T) {
	// The output always spans the longer of password and key.
	if got := len(encodeLoginPassword("ab")); got != len(loginXorKey) {
		t.Fatalf("short password encoded to %d chars, want %d", got, len(loginXorKey))
	}
	if got := len(encodeLoginPassword("a-very-long-password-value")); got != len("a-very-long-password-value") {
		t.Fatalf("long password encoded to %d chars, want %d", got, len("a-very-long-password-value"))
	}
}
