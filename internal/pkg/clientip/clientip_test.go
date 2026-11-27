package clientip

import (
	"net/http/httptest"
	"testing"
)

func TestIP(t *testing.T) {
	r, err := New([]string{"10.0.0.0/8, 127.0.0.1", "::1"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, peer string
		xff        []string
		want       string
	}{
		{"direct client, no header", "203.0.113.7:5000", nil, "203.0.113.7"},
		{"untrusted peer cannot spoof", "203.0.113.7:5000", []string{"1.2.3.4"}, "203.0.113.7"},
		{"behind one proxy", "10.0.0.2:5000", []string{"198.51.100.9"}, "198.51.100.9"},
		{"client-supplied entries left of the real client are ignored", "10.0.0.2:5000", []string{"6.6.6.6, 198.51.100.9"}, "198.51.100.9"},
		{"chain of trusted proxies", "10.0.0.2:5000", []string{"198.51.100.9, 10.1.1.1", "10.2.2.2"}, "198.51.100.9"},
		{"trusted proxy without header", "127.0.0.1:5000", nil, "127.0.0.1"},
		{"malformed hop stops the walk", "10.0.0.2:5000", []string{"198.51.100.9, not-an-ip"}, "10.0.0.2"},
		{"ipv6 loopback proxy", "[::1]:5000", []string{"2001:db8::5"}, "2001:db8::5"},
		{"ipv4-mapped peer", "[::ffff:10.0.0.2]:5000", []string{"198.51.100.9"}, "198.51.100.9"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = tc.peer
			for _, v := range tc.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			if got := r.IP(req); got != tc.want {
				t.Fatalf("IP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNoTrustedProxiesIgnoresHeader(t *testing.T) {
	r, err := New([]string{""}) // an unset ${HTTP_TRUSTED_PROXIES:}
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.0.0.2:5000"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := r.IP(req); got != "10.0.0.2" {
		t.Fatalf("IP = %q, want the peer", got)
	}
}

func TestNewRejectsGarbage(t *testing.T) {
	for _, bad := range []string{"10.0.0.0/33", "not-an-ip", "300.1.1.1"} {
		if _, err := New([]string{bad}); err == nil {
			t.Errorf("New(%q) accepted it", bad)
		}
	}
}

func TestRateLimitKey(t *testing.T) {
	cases := map[string]string{
		"203.0.113.7":              "203.0.113.7",
		"::ffff:203.0.113.7":       "203.0.113.7",
		"2001:db8:abcd:12::1":      "2001:db8:abcd:12::/64",
		"2001:db8:abcd:12:ffff::9": "2001:db8:abcd:12::/64",
		"::1":                      "::/64",
		"":                         "",
		"not-an-ip":                "not-an-ip",
	}
	for in, want := range cases {
		if got := RateLimitKey(in); got != want {
			t.Errorf("RateLimitKey(%q) = %q, want %q", in, got, want)
		}
	}
}
