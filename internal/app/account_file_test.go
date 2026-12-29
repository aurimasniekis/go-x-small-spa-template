package app_test

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/auth/oidc/oidctest"
	"github.com/aurimasniekis/go-x/auth/otp"
	"github.com/aurimasniekis/go-x/auth/rbac"
	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/httpapi"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/publish"
)

// testdata/accounts-before-switch.sqlite is a database with accounts of every
// kind, made by the template with its own account tables and go-x auth/webapi
// 0.9.0. A change to how accounts are kept must open it and find everything this
// file lists. Do not write it again from newer code. Its names are invented, so
// that "make init" finds no name of the template in it. Its key, passwords,
// codes and tokens are for this test only.
//
// How it was made, once: a throwaway test started the server of that time on an
// empty directory with accountsKey as the master key and a test identity
// provider, and did everything a person can do through the API: it added the
// accounts, turned on two-factor and used one recovery code, saved preferences,
// signed in with single sign-on, linked an identity, issued API tokens, added
// webhooks and disabled omar. A script then set fixed dates, put
// accountsIssuer in place of the test provider's address, disabled pia in the
// row alone, moved the end of the tokens to 2099, emptied the queued events and
// deliveries, added the table garden_notes, which stands for a product's own
// and refers to users, and vacuumed the file.
//
// Every password is apptest.AdminPassword.
const (
	accountsKey    = "test-only-key-for-old-accounts!!" // the 32 bytes of the master key
	accountsIssuer = "https://sso.example.com"
	veraTOTP       = "YA4YVDBDGPNCV5UTNYC26LIKCU7YHOO6"
	veraUsedCode   = "fm6x-4zmm-92a6-s17b"
	veraUnusedCode = "cd2j-hhz0-c1fy-e7cw"

	// The session cookies. omar's was ended when the account was disabled; the
	// one of pia was not, so only the account's row keeps it out.
	adminSession = "y4LNsK3cjJ333oEBZpcsE9uJvPT81G_r9jXlSt1hkqk"
	veraSession  = "8pv-IUXEb8Sfk2Y5VAl-Dzf9TpsNpqCKPCjxBRqubLU"
	ritaSession  = "wa9xRGjpaDgXtK53gPUEWGMAoX7Oxwt5rBY0PMVUEGU"
	omarSession  = "QhQ_1aAMkuIOZBhN7gMtRQT6zQBgDn4mzvO91W2cnEA"
	piaSession   = "dLlErxRMkaYApqeJLg1DvJpAGS-NnJs2UNwI_N9Bd1I"

	adminUserID = "usr_01mb04113jnh24gn811xmsqey6"
	qUserID     = "usr_01mb04119gqtqcf1x0b9xep1n0"
	veraUserID  = "usr_01mb0411btkf3qsxmrjnca0evd"
	lenaUserID  = "usr_01mb0411cvtghp51trt90xepc8"
	omarUserID  = "usr_01mb0411dv11qzktq96mn0zg4f"
	piaUserID   = "usr_01mb0411ezr4yk59pa5ctkyseq"
	ritaUserID  = "usr_01mb0411g3asxvhp76d1jg0wfz"
	nilsUserID  = "usr_01mb0411h98ap6m1gebja4p89z"
	samUserID   = "usr_01mb0411z0pmbte6qvbey8ar16"
)

// accountsFile returns a copy of the file, changed with SQL.
func accountsFile(t *testing.T, change ...string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/accounts-before-switch.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "old.sqlite")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	changeFile(t, file, change...)
	return file
}

// openAccounts starts a server on a copy of the file.
func openAccounts(t *testing.T) (*apptest.Server, *oidctest.IDP) {
	t.Helper()
	return serveAccounts(t, accountsFile(t))
}

// serveAccounts starts a server with single sign-on on a copy of the file. Its
// sessions are made current, or they would have ended of age, and its
// identities are moved to the address of the test's identity provider.
func serveAccounts(t *testing.T, file string) (*apptest.Server, *oidctest.IDP) {
	t.Helper()
	idp := oidctest.New(t)
	now := time.Now()
	changeFile(t, file,
		fmt.Sprintf("UPDATE auth_sessions SET last_seen_at = %d, expires_at = %d", now.UnixMilli(), now.Add(time.Hour).UnixMilli()),
		fmt.Sprintf("UPDATE user_identities SET issuer = '%s' WHERE issuer = '%s'", idp.Issuer(), accountsIssuer))
	s := ssoServer(t, idp, func(*config.OIDC) {})
	s.Reconfigure(func(c *config.Config) {
		c.Data.Database = file
		c.Secrets.MasterKey = gxconfig.NewSecret(base64.StdEncoding.EncodeToString([]byte(accountsKey)))
	})
	return s, idp
}

// oldUsers are the file's accounts, as the API lists them.
func oldUsers() []identity.User {
	u := func(hour int, id, name, display string, roles ...string) identity.User {
		out := identity.User{ID: id, Username: name, DisplayName: display, HasPassword: true, Roles: []rbac.Role{},
			CreatedAt: march(1, hour), UpdatedAt: march(2, hour)}
		for _, r := range roles {
			out.Roles = append(out.Roles, rbac.Role(r))
		}
		return out
	}
	admin := u(8, adminUserID, "admin", "", "admin")
	q := u(9, qUserID, "q", "Quentin Example", "viewer")
	vera := u(10, veraUserID, "vera", "Vera Example", "editor")
	vera.TwoFactorEnabled = true
	lena := u(11, lenaUserID, "lena", "Lena Example", "viewer")
	omar := u(12, omarUserID, "omar", "Omar Example", "admin")
	omar.Disabled = true
	pia := u(13, piaUserID, "pia", "Pia Example", "admin")
	pia.Disabled = true
	rita := u(14, ritaUserID, "rita", "Rita Example", "admin", "editor", "viewer")
	nils := u(15, nilsUserID, "nils", "Nils Example")
	sam := u(16, samUserID, "sam", "Sam Example", "viewer")
	sam.HasPassword = false
	return []identity.User{admin, lena, nils, omar, pia, q, rita, sam, vera}
}

// oldAccountHooks are the file's webhooks, each with who added it.
func oldAccountHooks() []publish.Webhook {
	hook := func(n int, id, name, path, hint, creatorID, creator string) publish.Webhook {
		return publish.Webhook{ID: id, Name: name, URL: "https://hooks.example.com/" + path, Enabled: true,
			EventTypes: []string{"user.*"}, SecretHint: hint, TimeoutSeconds: 10, MaxAttempts: 8,
			CreatedAt: march(3, 8+n), UpdatedAt: march(4, 8+n), Version: 1,
			CreatedBy: &publish.Creator{ID: creatorID, Name: creator}}
	}
	harborHook := hook(0, "whe_01mb041271bv2wh66j8qhw8s5h", "Harbor", "harbor", "wjgU", adminUserID, "admin")
	// Turned off by hand.
	lanternHook := hook(1, "whe_01mb04129z96fwt7r9benrcbfd", "Lantern", "lantern", "3TE4", ritaUserID, "rita")
	lanternHook.Enabled = false
	meadowHook := hook(2, "whe_01mb04129t950q8dv1g076twz3", "Meadow", "meadow", "TDfE", ritaUserID, "rita")
	quillHook := hook(3, "whe_01mb0412ca9v27zfe9zg9ns8dv", "Quill", "quill", "_8NE", omarUserID, "omar")
	quillHook.Enabled, quillHook.DisabledReason, quillHook.Version = false, "account_disabled", 2
	return []publish.Webhook{harborHook, lanternHook, meadowHook, quillHook}
}

// checkKept reads what no answer of the API shows.
func checkKept(t *testing.T, s *apptest.Server) {
	t.Helper()
	for query, want := range map[string][]string{
		// vera's recovery codes, and the one that is used.
		"SELECT count(*) FROM user_recovery_codes WHERE user_id = '" + veraUserID + "'": {"10"},
		"SELECT user_id || ' ' || hex(substr(digest, 1, 8)) || ' ' || used_at FROM user_recovery_codes WHERE used_at <> 0": {
			veraUserID + " EB8D16376BBAD83D 1798521784108"},
		"SELECT user_id || ' ' || revoked_at FROM auth_sessions WHERE revoked_at <> 0 ORDER BY revoked_at": {
			veraUserID + " 1798521783981", veraUserID + " 1798521784139", omarUserID + " 1798521784830"},
		// Whose token, when it ends and when it was revoked.
		"SELECT owner_id || ' ' || expires_at || ' ' || revoked_at FROM auth_api_tokens ORDER BY owner_id": {
			adminUserID + " 4070908800000 0", omarUserID + " 4070908800000 1798521784831",
			piaUserID + " 4070908800000 0", ritaUserID + " 4070908800000 0"},
		"SELECT id || ' ' || totp_last_step FROM users WHERE totp_last_step <> 0": {veraUserID + " 59950726"},
		// The end of each sealed secret.
		"SELECT hex(substr(secret, -16)) FROM webhook_endpoints ORDER BY id": {
			"4ADB8CB2642336E5BA77BC697DDA6D55", "19F63D2BF7D52CEA716C432B71A7C2FC",
			"1903E6D776E9046307ABD646D6D1D5CC", "95B7402E10C9C148299843365C8B26F1"},
	} {
		if got := column(t, s, query); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", query, got, want)
		}
	}
}

// column returns the one column a query selects.
func column(t *testing.T, s *apptest.Server, query string) (out []string) {
	t.Helper()
	rows, err := s.Store.Read().QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// checkAccounts compares what the server answers with what the file holds.
func checkAccounts(t *testing.T, s *apptest.Server) {
	t.Helper()
	admin := s.Admin()
	var users list[identity.User]
	admin.Want(http.StatusOK, "GET", "/api/v1/users", nil, &users)
	sameJSON(t, "users", users.Items, oldUsers())
	var hooks list[publish.Webhook]
	admin.Want(http.StatusOK, "GET", "/api/v1/webhooks", nil, &hooks)
	sameJSON(t, "webhooks", hooks.Items, oldAccountHooks())

	for name, want := range map[string]map[string]any{
		"admin": {"theme": "dark", "tables": map[string]any{"users": map[string]any{"density": "compact"}}},
		"q":     {"theme": "light"},
		"rita":  {},
	} {
		var p struct {
			Value map[string]any `json:"value"`
		}
		s.SignIn(name, apptest.AdminPassword).Want(http.StatusOK, "GET", "/api/v1/preferences", nil, &p)
		sameJSON(t, "preferences of "+name, p.Value, want)
	}

	// The product's table still names the same accounts.
	notes := column(t, s, `SELECT a.username || '|' || coalesce(c.username, '') || '|' || n.body
		FROM garden_notes n JOIN users a ON a.id = n.author_id LEFT JOIN users c ON c.id = n.checked_by ORDER BY n.id`)
	want := []string{"admin||water the ferns", "vera|q|prune the roses", "omar|omar|order seeds", "sam||mow the lawn", "q|nils|turn the compost"}
	if !slices.Equal(notes, want) {
		t.Errorf("notes %q, want %q", notes, want)
	}
	checkKept(t, s)
}

func TestAccountsFromBefore(t *testing.T) {
	t.Parallel()
	s, _ := openAccounts(t)
	checkAccounts(t, s)
	// A second start finds the file as the first one left it.
	s.Restart()
	checkAccounts(t, s)
}

// me is what a test reads of the signed-in account.
type me struct {
	User struct {
		ID string `json:"id"`
	} `json:"user"`
	Roles   []rbac.Role `json:"roles"`
	Limited bool        `json:"limited"`
}

func whoIs(c *apptest.Client) (m me) {
	c.Want(http.StatusOK, "GET", "/api/v1/auth/me", nil, &m)
	return m
}

// halfSignedIn gives vera's password, which leaves the second factor to give.
func halfSignedIn(t *testing.T, s *apptest.Server) *apptest.Client {
	t.Helper()
	c := s.Anonymous()
	var m me
	c.Want(http.StatusOK, "POST", "/api/v1/auth/login", map[string]string{"username": "vera", "password": apptest.AdminPassword}, &m)
	if !m.Limited {
		t.Fatal("the password alone signed vera in")
	}
	c.Renewed()
	return c
}

func TestSignInFromBefore(t *testing.T) {
	t.Parallel()
	s, idp := openAccounts(t)
	for _, u := range oldUsers() {
		if u.Disabled || !u.HasPassword || u.TwoFactorEnabled {
			continue
		}
		m := whoIs(s.SignIn(u.Username, apptest.AdminPassword))
		if m.User.ID != u.ID || !slices.Equal(m.Roles, u.Roles) {
			t.Errorf("%s signed in as %+v", u.Username, m)
		}
	}

	secret, err := otp.DecodeSecret(veraTOTP)
	if err != nil {
		t.Fatal(err)
	}
	var totp otp.TOTP
	c := halfSignedIn(t, s)
	c.Want(http.StatusOK, "POST", "/api/v1/auth/login/2fa", map[string]string{"code": totp.Code(secret, totp.Step(time.Now()))}, nil)
	if m := whoIs(c); m.Limited || m.User.ID != veraUserID {
		t.Errorf("with a code from the app: %+v", m)
	}
	halfSignedIn(t, s).Want(http.StatusOK, "POST", "/api/v1/auth/login/2fa", map[string]string{"recovery_code": veraUnusedCode}, nil)

	// Single sign-on reaches the account that has the identity.
	for subject, id := range map[string]string{"invented-subject-sam": samUserID, "invented-subject-lena": lenaUserID} {
		idp.ModifyClaims(func(m map[string]any) { m["sub"] = subject })
		c, end := signInSSO(t, s, idp)
		if end.Path != "/users" {
			t.Fatalf("%s ended at %s", subject, end)
		}
		if m := whoIs(c); m.User.ID != id {
			t.Errorf("%s signed in as %+v", subject, m)
		}
	}

	// A recovery code works once, and a disabled account not at all.
	for _, code := range []string{veraUsedCode, veraUnusedCode} {
		halfSignedIn(t, s).Want(http.StatusUnauthorized, "POST", "/api/v1/auth/login/2fa", map[string]string{"recovery_code": code}, nil)
	}
	for _, name := range []string{"omar", "pia"} {
		s.Anonymous().Want(http.StatusUnauthorized, "POST", "/api/v1/auth/login",
			map[string]string{"username": name, "password": apptest.AdminPassword}, nil)
	}
}

func TestSessionsFromBefore(t *testing.T) {
	t.Parallel()
	s, _ := openAccounts(t)
	withCookie := func(status int, path, session string, out any) {
		t.Helper()
		s.Anonymous().Want(status, "GET", path, nil, out, http.Header{"Cookie": {httpapi.CookieName + "=" + session}})
	}
	for session, id := range map[string]string{adminSession: adminUserID, veraSession: veraUserID, ritaSession: ritaUserID} {
		var m me
		withCookie(http.StatusOK, "/api/v1/auth/me", session, &m)
		if m.User.ID != id {
			t.Errorf("the session of %s signs in as %+v", id, m)
		}
	}
	for _, session := range []string{omarSession, piaSession} {
		withCookie(http.StatusUnauthorized, "/api/v1/preferences", session, nil)
	}

	var tokens []struct {
		Name string `json:"name"`
		Hint string `json:"hint"`
	}
	s.Admin().Want(http.StatusOK, "GET", "/api/v1/auth/tokens", nil, &tokens)
	if len(tokens) != 1 || tokens[0].Name != "admin's script" || tokens[0].Hint != "Kcq8" {
		t.Errorf("the administrator's tokens: %+v", tokens)
	}
}

// template:begin

// A token starts with the application's name, so the file's tokens work in the
// template only.
func TestTokensFromBefore(t *testing.T) {
	t.Parallel()
	s, _ := openAccounts(t)
	for _, token := range []string{
		"starter_at_A6k7Evlcc9F06F2Bi2JHSHIIX5G8sCvBTmXZl3vKcq8", // admin
		"starter_at_niFR1LsFTM7goq2pS6POgGvOCYtN6Fci_kfQcYJkzcA", // rita
	} {
		s.WithToken(token).Want(http.StatusOK, "GET", "/api/v1/users", nil, nil)
	}
	for _, token := range []string{
		"starter_at_C-w7Ky26_mUtRcLMx7FvS74lw66jrBKMYd3HKuzG9i0", // omar, revoked
		"starter_at_w0PDqzCENLilaKlqgaW6hmtHztrY6vGZ2Jge3abXdWQ", // pia, disabled
	} {
		s.WithToken(token).Want(http.StatusUnauthorized, "GET", "/api/v1/users", nil, nil)
	}
}

// template:end

// A name of one letter that is there already can be saved again. A new one needs
// two characters.
func TestOneLetterName(t *testing.T) {
	t.Parallel()
	s, _ := openAccounts(t)
	admin := s.Admin()
	var saved identity.User
	admin.Put(http.StatusOK, "/api/v1/users/"+qUserID, map[string]any{"username": "q", "display_name": "Q. Example", "roles": []string{"viewer"}}, &saved)
	if saved.Username != "q" || saved.DisplayName != "Q. Example" {
		t.Errorf("saved %+v", saved)
	}
	admin.Put(http.StatusOK, "/api/v1/users/"+qUserID, map[string]any{"username": " Q ", "display_name": "Q.", "roles": []string{"viewer"}}, &saved)
	if saved.Username != "q" || saved.DisplayName != "Q." {
		t.Errorf("saved %+v", saved)
	}
	s.SignIn("q", apptest.AdminPassword)
	fieldRefused(t, admin, newUser("z", "viewer"), "username")
	admin.Put(http.StatusUnprocessableEntity, "/api/v1/users/"+qUserID, map[string]any{"username": "z", "roles": []string{"viewer"}}, nil)
}

func TestAccountCreatedDisabled(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	in := newUser("dora", "viewer")
	in["disabled"] = true
	var dora identity.User
	s.Admin().Want(http.StatusCreated, "POST", "/api/v1/users", in, &dora)
	if !dora.Disabled {
		t.Errorf("created %+v", dora)
	}
	s.Anonymous().Want(http.StatusUnauthorized, "POST", "/api/v1/auth/login",
		map[string]string{"username": "dora", "password": apptest.AdminPassword}, nil)
}
