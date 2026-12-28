package settings

import (
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nats-io/jwt/v2"

	"github.com/aurimasniekis/go-pulse/pkg/pulse"
	"github.com/aurimasniekis/go-pulse/pkg/pulse/envelope"
	"github.com/aurimasniekis/go-x/apperr"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

// GeneralValues are settings that fit nowhere else.
type GeneralValues struct {
	InstanceName string `json:"instance_name" maxLength:"100" doc:"Name of this installation, shown in the interface"`
	Timezone     string `json:"timezone" doc:"IANA time zone the interface shows times in; empty: the browser's"`
}

// General is the section of GeneralValues.
//
//nolint:gochecknoglobals // read-only definition
var General = Define("general", "General", func() GeneralValues { return GeneralValues{InstanceName: config.Title} },
	func(s *GeneralValues, v *apperr.Validation) {
		s.InstanceName = strings.TrimSpace(s.InstanceName)
		v.Check(s.InstanceName != "", "instance_name", "must not be empty")
		if s.Timezone != "" {
			_, err := time.LoadLocation(s.Timezone)
			v.Check(err == nil && s.Timezone != "Local", "timezone", "%q is not a time zone such as Europe/Vilnius", s.Timezone)
		}
	}, nil)

// RetentionValues say after how many days history is deleted. 0 keeps it.
type RetentionValues struct {
	AuditDays      int `json:"audit_days" minimum:"0" maximum:"36500" doc:"Audit events; 0: keep forever"`
	MCPDays        int `json:"mcp_days" minimum:"0" maximum:"36500" doc:"The log of MCP tool calls; 0: keep forever"`
	DeliveriesDays int `json:"deliveries_days" minimum:"0" maximum:"36500" doc:"Finished webhook deliveries and published events; 0: keep forever"`
}

// Retention is the section of RetentionValues.
//
//nolint:gochecknoglobals // read-only definition
var Retention = Define("retention", "Retention",
	func() RetentionValues { return RetentionValues{AuditDays: 365, MCPDays: 30, DeliveriesDays: 30} },
	func(s *RetentionValues, v *apperr.Validation) {
		v.Check(s.AuditDays >= 0, "audit_days", "must not be negative")
		v.Check(s.MCPDays >= 0, "mcp_days", "must not be negative")
		v.Check(s.DeliveriesDays >= 0, "deliveries_days", "must not be negative")
	}, nil)

// MCPValues limit what MCP clients may do, below what their token may.
type MCPValues struct {
	ReadOnly      bool     `json:"read_only" doc:"Offer only tools that change nothing"`
	DisabledTools []string `json:"disabled_tools" doc:"Names of tools that are not offered"`
}

// MCP is the section of MCPValues.
//
//nolint:gochecknoglobals // read-only definition
var MCP = Define("mcp", "MCP", func() MCPValues { return MCPValues{DisabledTools: []string{}} },
	func(s *MCPValues, _ *apperr.Validation) {
		if s.DisabledTools == nil {
			s.DisabledTools = []string{}
		}
	}, nil)

// PulseValues are the connection to Pulse.
type PulseValues struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url" maxLength:"2000" doc:"NATS URL of Pulse, such as tls://pulse.example.com:4222"`
	Prefix  string `json:"prefix" maxLength:"200" doc:"Subject prefix of published events"`
	// CA is Pulse's certificate authority when it is not publicly trusted.
	CA               string `json:"ca" required:"false" maxLength:"16384" doc:"PEM certificate of Pulse's CA, when it is not publicly trusted"`
	Credentials      string `json:"credentials,omitempty" writeOnly:"true" maxLength:"16384" doc:"The .creds file Pulse issued; leave out to keep the stored one"`
	ClearCredentials bool   `json:"clear_credentials,omitempty" writeOnly:"true" doc:"Remove the stored credentials"`
	HasCredentials   bool   `json:"has_credentials" required:"false" readOnly:"true" doc:"Credentials are stored"`
}

// Pulse is the section of PulseValues.
//
//nolint:gochecknoglobals // read-only definition
var Pulse = Define("pulse", "Pulse", func() PulseValues { return PulseValues{Prefix: "evt." + config.Name} },
	func(s *PulseValues, v *apperr.Validation) {
		s.URL = strings.TrimSpace(s.URL)
		if s.URL != "" || s.Enabled {
			v.Check(validAddresses(s.URL), "url",
				"must be a URL such as tls://pulse.example.com:4222, or several separated by commas, "+
					"each with its scheme, without a password")
		}
		v.Check(ValidPrefix(s.Prefix), "prefix",
			"must start with \"evt.\" and have only a to z, 0 to 9, _ and - between the dots, such as evt.%s", config.Name)
		v.Check(s.CA == "" || strings.Contains(s.CA, "-----BEGIN CERTIFICATE-----"), "ca", "must be a PEM certificate")
		if s.Credentials != "" {
			problem := credsProblem(s.Credentials)
			v.Check(problem == "", "credentials", "%s", problem)
		}
	},
	func(s *PulseValues) []Secret {
		return []Secret{{"credentials", &s.Credentials, &s.ClearCredentials, &s.HasCredentials}}
	})

// ValidPrefix says whether events under this subject prefix are ones Pulse
// takes.
func ValidPrefix(prefix string) bool { return envelope.ValidateSubject(prefix+".a.b") == nil }

// validAddresses checks each address of a list, split as nats.go splits it.
func validAddresses(list string) bool {
	found := false
	for _, a := range strings.Split(list, ",") {
		if a = strings.TrimSpace(a); a == "" {
			continue
		}
		u, err := url.Parse(a)
		if err != nil || u.Host == "" || userEnd(a) >= 0 || strings.ContainsAny(a, "?#") {
			return false
		}
		switch u.Scheme {
		case "nats", "tls":
			if u.Path != "" && u.Path != "/" {
				return false
			}
		case "ws", "wss": // a path is part of where a WebSocket is
		default:
			return false
		}
		found = true
	}
	return found
}

// addressStart is where a list begins its next address: a comma and a scheme.
var addressStart = regexp.MustCompile(`(?i),\s*(?:nats|tls|wss?)://`) //nolint:gochecknoglobals // constant

// userEnd is where the last "@" of a text starts, also an encoded one, or -1.
func userEnd(s string) int { return max(strings.LastIndex(s, "@"), strings.LastIndex(s, "%40")) }

// shownAddress is what may be shown of a list of addresses: no user
// information. When in doubt it shows less, but keeps the hosts.
func shownAddress(list string) string {
	var parts []string
	from := 0
	for _, at := range addressStart.FindAllStringIndex(list, -1) {
		parts = append(parts, list[from:at[0]])
		from = at[0] + 1
	}
	parts = append(parts, list[from:])
	withUser := userEnd(list) >= 0
	var shown []string
	// From a text that is not a server up to the next "@", nothing is shown.
	hidden := false
	for _, part := range parts {
		at := userEnd(part)
		cut := at >= 0
		// An encoded "@" can be a part of a user name, so only after a real one
		// is a path known to be a path.
		plain := cut && part[at] == '@' && readAsServer(part, at)
		if cut {
			// Showing what follows would name another server. When it cannot be
			// read, the next parts may go on from it.
			if inPath(part) {
				hidden = hidden || slices.ContainsFunc(strings.Split(dropUser(part), ","),
					func(a string) bool { return !showable(a, withUser) })
				continue
			}
			part, hidden = dropUser(part), false
		}
		for i, a := range strings.Split(part, ",") {
			// What follows the user information is a server.
			if plain && i == 0 {
				a = dropPath(a)
			}
			if hidden = hidden || !showable(a, withUser); !hidden {
				shown = append(shown, a)
			}
		}
	}
	return strings.TrimSpace(strings.Join(shown, ","))
}

// dropUser drops what is before the last "@", apart from the scheme.
func dropUser(address string) string {
	at := userEnd(address)
	_, rest, encoded := strings.Cut(address[at:], "%40")
	if !encoded {
		rest = address[at+1:]
	}
	switch scheme, _, _ := strings.Cut(address[:at], "://"); strings.ToLower(strings.TrimSpace(scheme)) {
	case "nats", "tls", "ws", "wss":
		return scheme + "://" + rest
	}
	return rest
}

// inPath says whether the last "%40" of a text comes after a "/" of the same
// address, where it may be a part of the path and not the end of a user name.
func inPath(address string) bool {
	at := userEnd(address)
	if !strings.HasPrefix(address[at:], "%40") {
		return false
	}
	before := address[:at]
	if _, rest, ok := strings.Cut(before, "://"); ok {
		before = rest
	}
	before = before[strings.LastIndex(before, "@")+1:]
	return strings.Contains(before[strings.LastIndex(before, ",")+1:], "/")
}

// readAsServer says whether nats.go reads the text before the "@" as an address
// whose host is the text after it: only then is a path known to be a path.
func readAsServer(part string, at int) bool {
	a := part[strings.LastIndex(part[:at], ",")+1:]
	a, _, _ = strings.Cut(a, ",")
	a = strings.TrimSpace(a)
	if !strings.Contains(a, "://") {
		a = "nats://" + a
	}
	u, err := url.Parse(a)
	host, _, _ := strings.Cut(part[at+1:], ",")
	host, _, _ = strings.Cut(host, "/")
	return err == nil && u.Host != "" && u.Host == strings.TrimSpace(host)
}

// dropPath drops the path of a server that is not a WebSocket one: nats.go
// does not use it.
func dropPath(address string) string {
	scheme, rest, ok := strings.Cut(address, "://")
	if !ok {
		scheme, rest = "", address
	}
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "ws", "wss":
		return address
	}
	host, path, _ := strings.Cut(rest, "/")
	// Without a host before it, the text is not a server: showable says so.
	if path == "" || host == "" {
		return address
	}
	return address[:len(address)-len(rest)] + host
}

// showable says whether nats.go would read an address as a server. In a list
// with user information it also must have nothing after the server, where a
// WebSocket path is part of the server.
func showable(address string, withUser bool) bool {
	a := strings.TrimSpace(address)
	if a == "" {
		return true
	}
	if !strings.Contains(a, "://") {
		a = "nats://" + a
	}
	u, err := url.Parse(a)
	if err != nil || u.Host == "" {
		return false
	}
	if !withUser {
		return true
	}
	if strings.ContainsAny(a, "?#") {
		return false
	}
	return u.Scheme == "ws" || u.Scheme == "wss" || u.Path == "" || u.Path == "/"
}

func (s *PulseValues) show() { s.URL = shownAddress(s.URL) }

// credsProblem says what is wrong with a .creds file for Pulse, or "".
func credsProblem(creds string) string {
	if _, err := jwt.ParseDecoratedJWT([]byte(creds)); err != nil || !strings.Contains(creds, "-----BEGIN NATS USER JWT-----") {
		return "must be a NATS .creds file, with the user's JWT and NKEY seed"
	}
	if _, err := jwt.ParseDecoratedNKey([]byte(creds)); err != nil {
		return "has no user NKEY seed; paste the whole .creds file"
	}
	if _, err := pulse.ClientIDFromCreds([]byte(creds)); err != nil {
		return "is not one Pulse issued: its user JWT has no pulse-client tag"
	}
	return ""
}

// WebhooksValues are the network policy of webhooks.
type WebhooksValues struct {
	AllowHTTP       bool     `json:"allow_http" doc:"Allow http:// addresses, not only https://"`
	AllowedNetworks []string `json:"allowed_networks" doc:"Private networks webhooks may reach, such as 10.0.5.0/24; public addresses are always allowed"`
}

// Webhooks is the section of WebhooksValues.
//
//nolint:gochecknoglobals // read-only definition
var Webhooks = Define("webhooks", "Webhooks", func() WebhooksValues { return WebhooksValues{AllowedNetworks: []string{}} },
	func(s *WebhooksValues, v *apperr.Validation) {
		if s.AllowedNetworks == nil {
			s.AllowedNetworks = []string{}
		}
		for _, n := range s.AllowedNetworks {
			_, err := netip.ParsePrefix(n)
			v.Check(err == nil, "allowed_networks", "%q is not a range such as 10.0.5.0/24", n)
		}
	}, nil)
