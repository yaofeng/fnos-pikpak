package main

import "testing"

func TestResolveCSListen(t *testing.T) {
	cases := []struct {
		flag, env, dev, want string
	}{
		{"", "", "", ":8788"},
		{"", "", "127.0.0.1:8787", ""},
		{"", "127.0.0.1:9999", "", "127.0.0.1:9999"},
		{"off", "", "", ""},
		{"", "off", "", ""},
		{"127.0.0.1:18080", "127.0.0.1:9999", "", "127.0.0.1:18080"},
	}
	for _, c := range cases {
		if got := resolveCSListen(c.flag, c.env, c.dev); got != c.want {
			t.Fatalf("resolveCSListen(%q,%q,%q)=%q want %q", c.flag, c.env, c.dev, got, c.want)
		}
	}
}