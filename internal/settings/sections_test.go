package settings

import "testing"

// Lists as earlier versions may have stored them. What is shown keeps the
// addresses and nothing of the user information.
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
		"nats://a,u:hidden@b":              "nats://b", // the comma may be part of a password
		"nats://a,http://u:hidden@b":       "nats://b",
		"u:hidden@a,nats://u:pw@b":         "a,nats://b",
		"wss://a/path,wss://u:hidden@b/ws": "wss://a/path,wss://b/ws",
	} {
		if got := shownAddress(stored); got != want {
			t.Errorf("%q is shown as %q, want %q", stored, got, want)
		}
	}
}
