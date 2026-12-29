package app_test

import (
	"encoding/base64"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	gxconfig "github.com/aurimasniekis/go-x/config"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// testdata/before-sqlbackup.sqlite is a backup made by the backup command from
// before go-x sqlbackup, which wrote one file and no manifest. Do not write it
// again from newer code. It holds the administrator of the tests and one user,
// and its key is for this test only.
const oldBackupKey = "test-only-key-for-old-backups!!!" // the 32 bytes of the master key

// A backup from before the change is restored by copying it in place of the
// database, and the backup command leaves it alone.
func TestRestoreOldBackup(t *testing.T) {
	t.Parallel()
	old, err := os.ReadFile("testdata/before-sqlbackup.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	s := apptest.New(t, func(c *config.Config) {
		c.Secrets.MasterKey = gxconfig.NewSecret(base64.StdEncoding.EncodeToString([]byte(oldBackupKey)))
		cfg = *c
	})
	kept := filepath.Join(cfg.BackupDir(), config.Name+"-20260301T120000Z.db")
	if err := os.MkdirAll(cfg.BackupDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, old, 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		at := time.Now().Add(time.Duration(i) * time.Second)
		if _, err := store.Backup(t.Context(), cfg.DatabasePath(), cfg.BackupDir(), 1, at, slog.New(slog.DiscardHandler)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatal("the command removed a backup without a manifest: ", err)
	}
	if n := category(t, s.Admin(), "backups").Count; n != 2 {
		t.Errorf("%d backups listed", n)
	}

	restored := filepath.Join(t.TempDir(), "restored.db")
	if err := os.WriteFile(restored, old, 0o600); err != nil {
		t.Fatal(err)
	}
	s.Reconfigure(func(c *config.Config) { c.Data.Database = restored })
	var users list[user]
	s.Admin().Want(http.StatusOK, "GET", "/api/v1/users", nil, &users)
	if !slices.ContainsFunc(users.Items, func(u user) bool { return u.Username == "in-old-backup" }) {
		t.Errorf("restored users: %+v", users.Items)
	}
}
