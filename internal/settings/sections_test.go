package settings

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

// What is shown of a list.
func TestShownAddress(t *testing.T) {
	for stored, want := range map[string]string{
		"":                                 "",
		"nats://a:4222":                    "nats://a:4222",
		"nats://a:4222, tls://b:4222,":     "nats://a:4222, tls://b:4222,",
		"nats://a:4222,b:4222":             "nats://a:4222,b:4222",
		"nats://u:hidden@a":                "nats://a",
		"nats://u:hidden@a,nats://u:pw@b":  "nats://a,nats://b",
		"nats://a,nats://u:hidden@b":       "nats://a,nats://b",
		"nats://u:hidden@a, TLS://pw@b,c":  "nats://a, TLS://b,c",
		"nats://u:hid,den@a,nats://b":      "nats://a,nats://b",
		"nats://u:12,34@a":                 "nats://a",
		"nats://hid,den@a":                 "nats://a",
		"nats://u:hid@den@a":               "nats://a",
		"nats://u:p@ss,word@a":             "nats://a",
		"nats://u:hid/den@a,nats://b":      "nats://a,nats://b",
		"nats://u:hid%40den%2C@a":          "nats://a",
		"nats://a,u:hidden@b":              "nats://b",
		"nats://a,http://u:hidden@b":       "nats://b",
		"u:hidden@a,nats://u:pw@b":         "a,nats://b",
		"wss://a/path,wss://u:hidden@b/ws": "wss://a/path,wss://b/ws",

		"nats://a,nats://u:hidden,nats://x@h":   "nats://a,nats://h",
		"nats://a, nats://u:hidden, nats://x@h": "nats://a, nats://h",
		"nats://a,NATS://u:hidden,NATS://x@h":   "nats://a,NATS://h",
		"nats://a,nats://u:hidden/,nats://x@h":  "nats://a,nats://h",
		"nats://a,nats://u:hidden#,nats://x@h":  "nats://a,nats://h",
		"nats://a,nats://u:hidden?,nats://x@h":  "nats://a,nats://h",
		"nats://a,nats://u:hidden\\,nats://x@h": "nats://a,nats://h",
		"nats://u:hidden,nats://x@h":            "nats://h",
		"nats://u:hidden,den,nats://x@h":        "nats://h",
		"nats://u:hidden,nats://den,tls://x@h":  "tls://h",
		"nats://u:12/hidden,den,nats://x@h":     "nats://h",
		"nats://u:12?hidden,nats://x@h":         "nats://h",
		"nats://u:12#hidden,nats://x@h":         "nats://h",
		"tls://u:12/hidden,nats://x@h":          "nats://h",
		"nats://a,nats://u:hidden%40b":          "nats://a,nats://b",
		"nats://u:hidden%40a":                   "nats://a",
		"u:hidden%40a":                          "a",
		"nats://a:4222/,nats://u:hidden@b:4222": "nats://a:4222/,nats://b:4222",
		"nats://u:hidden@a/,nats://pw@[::1]:1":  "nats://a/,nats://[::1]:1",
		"nats://a/x,nats://b?y":                 "nats://a/x,nats://b?y",
		"nats://u:hidden":                       "",
		"wss://h/a%40b":                         "",
		"wss://u:hidden@h/a%40b":                "",
		"nats://a,wss://h/a%40b,nats://c":       "nats://a,nats://c",
		"nats://u:hidden@h/x":                   "nats://h",
		"tls://u:hidden@h:1/x/y,nats://b":       "tls://h:1,nats://b",
		"u:hidden@h/x":                          "h",

		"nats://a1,nats://u:pa%40word/x":               "nats://a1",
		"wss://u:a/b%40z|bad z,nats://word,nats://w@h": "nats://h",
		"nats://u@/x,word":                             "",
		"wss://u:a/b%40z,nats://c,nats://w@h":          "nats://c,nats://h",
		"nats://u:p/a@word/x":                          "",
		"nats://u:p/a @word/x":                         "",
	} {
		if got := shownAddress(stored); got != want {
			t.Errorf("%q is shown as %q, want %q", stored, got, want)
		}
	}
}

// Every host of an ordinary list is shown, and nothing of the user
// information.
func TestShownAddressKeepsHosts(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	pick := func(of ...string) string { return of[r.IntN(len(of))] }
	for range 20000 {
		ws := r.IntN(4) == 0
		var list, want []string
		for range 1 + r.IntN(4) {
			host := pick("a", "pulse.example.com", "10.0.0.1", "[::1]", "localhost") + pick("", ":4222", ":"+strconv.Itoa(1+r.IntN(65535)))
			scheme := pick("nats://", "tls://", "NATS://")
			path := pick("", "/")
			if ws {
				scheme, path = pick("ws://", "wss://"), pick("", "/", "/nats", "/a/b")
			}
			user := ""
			if r.IntN(2) == 0 {
				user = "hidden" + pick("", ":", ",", "/", "?", "#", "@", " ", "%40", "\\") + pick("hidden", "12", "")
				user += pick("@", "%40")
			}
			space := pick("", " ")
			if len(list) == 0 {
				space = ""
			}
			list = append(list, space+scheme+user+host+path)
			// After a "/" a "%40" can be a part of a path, so nothing of such an
			// address is shown.
			if !strings.Contains(user, "/") || !strings.HasSuffix(user, "%40") {
				want = append(want, space+scheme+host+path)
			}
		}
		stored := strings.Join(list, ",")
		if got, want := shownAddress(stored), strings.TrimSpace(strings.Join(want, ",")); got != want {
			t.Fatalf("%q is shown as %q, want %q", stored, got, want)
		}
	}
}
