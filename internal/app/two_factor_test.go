package app_test

import (
	"net/http"
	"testing"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
)

// twoFactorState reads what a second factor leaves in the database: whether
// it is on, whether a secret is stored, and how many recovery codes are left.
func twoFactorState(t *testing.T, s *apptest.Server, userID string) (enabled int64, secret bool, codes int64) {
	t.Helper()
	var secretNull bool
	err := s.Store.DB.Read().QueryRowContext(t.Context(), `SELECT totp_enabled, totp_secret IS NULL,
		(SELECT count(*) FROM user_recovery_codes WHERE user_id = users.id) FROM users WHERE id = ?`, userID).
		Scan(&enabled, &secretNull, &codes)
	if err != nil {
		t.Fatal(err)
	}
	return enabled, !secretNull, codes
}

// An administrator's reset turns two-factor off completely: the secret and the
// recovery codes are removed, and the password alone signs in again.
func TestAdministratorResetsTwoFactor(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "viewer"), &bob)
	a := &account{t: t, s: s, id: bob.ID, browser: s.SignIn("bob", apptest.AdminPassword)}
	a.enable()
	if enabled, secret, codes := twoFactorState(t, s, bob.ID); enabled != 1 || !secret || codes == 0 {
		t.Fatalf("two-factor is not on: enabled %d, secret %v, %d recovery codes", enabled, secret, codes)
	}

	admin.Want(http.StatusNoContent, "POST", "/api/v1/users/"+bob.ID+"/reset-two-factor", nil, nil)

	if enabled, secret, codes := twoFactorState(t, s, bob.ID); enabled != 0 || secret || codes != 0 {
		t.Errorf("after the reset: enabled %d, secret %v, %d recovery codes", enabled, secret, codes)
	}
	s.SignIn("bob", apptest.AdminPassword) // fails the test unless the password alone signs in
}

// An account with two-factor on makes and revokes its own API token, as the
// session that passed the second factor.
func TestTwoFactorAccountMakesAndRevokesToken(t *testing.T) {
	t.Parallel()
	s := apptest.New(t)
	admin := s.Admin()
	var bob user
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("bob", "admin"), &bob)
	a := &account{t: t, s: s, id: bob.ID, browser: s.SignIn("bob", apptest.AdminPassword)}
	a.enable()

	issued := issue(t, a.browser, "audit", "read")
	s.WithToken(issued.Token).Want(http.StatusOK, "GET", "/api/v1/audit-events?limit=1", nil, nil)
	a.browser.Want(http.StatusNoContent, "DELETE", "/api/v1/auth/tokens/"+issued.ID, nil, nil)
	s.WithToken(issued.Token).Want(http.StatusUnauthorized, "GET", "/api/v1/audit-events?limit=1", nil, nil)
}
