package app_test

import (
	"bytes"
	"encoding/base64"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/app"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/identity"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Single sign-on may not create accounts that manage users. Where it creates no
// account, the role is not used.
func TestSingleSignOnRoleThatManagesUsers(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{config.ProvisionJIT, ""} {
		t.Run("provisioning "+mode, func(t *testing.T) {
			t.Parallel()
			a, err := app.New(t.Context(), config.Config{
				Data: config.Data{Dir: t.TempDir()}, Features: config.AllFeatures(),
				HTTP: config.HTTP{ExternalURL: "http://127.0.0.1"},
				Auth: config.Auth{OIDC: config.OIDC{Issuer: "https://id.example.com", ClientID: "client", Provisioning: mode, JITRole: "admin"}},
			}, app.Options{Log: slog.New(slog.DiscardHandler), PasswordParams: apptest.PasswordParams()})
			if err == nil {
				if err := a.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if mode != config.ProvisionJIT {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "auth.oidc.jit_role") {
				t.Errorf("started with %v", err)
			}
		})
	}
}

// A role that stops the start leaves a database of the old form as it was, so
// the version before can still open it.
func TestJITRoleIsCheckedBeforeTheDatabaseIsChanged(t *testing.T) {
	t.Parallel()
	path := accountsFile(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	start := func(role string) error {
		o := app.Options{Log: slog.New(slog.DiscardHandler), PasswordParams: apptest.PasswordParams()}
		// A role of its own that may manage users.
		app.AddPermissions(&o, identity.Permission{Permission: identity.UsersManage, Label: "Manage users", From: identity.RoleEditor})
		a, err := app.New(t.Context(), config.Config{
			Data:     config.Data{Dir: filepath.Dir(path), Database: path},
			Secrets:  config.Secrets{MasterKey: gxconfig.NewSecret(base64.StdEncoding.EncodeToString([]byte(accountsKey)))},
			Features: config.AllFeatures(),
			HTTP:     config.HTTP{ExternalURL: "http://127.0.0.1"},
			Auth:     config.Auth{OIDC: config.OIDC{Issuer: "https://id.example.com", ClientID: "client", Provisioning: config.ProvisionJIT, JITRole: role}},
		}, o)
		if err != nil {
			return err
		}
		return a.Close()
	}

	for _, role := range []string{"admin", "editor"} {
		if err := start(role); err == nil || !strings.Contains(err.Error(), "auth.oidc.jit_role") {
			t.Fatalf("%s: started with %v", role, err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("the database was changed")
	}
	if entries, err := os.ReadDir(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	} else if len(entries) != 1 {
		t.Errorf("made beside the database: %v", entries)
	}

	if err := start("viewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(store.SnapshotDir(path)); err != nil {
		t.Errorf("no snapshot, so the file was not of the old form: %v", err)
	}
}
