package app_test

import (
	"log/slog"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/apptest"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// Sessions and data survive a restart, and a backup restored in place of the
// database brings back what was there when it was made.
func TestRestartAndRestore(t *testing.T) {
	t.Parallel()
	var cfg config.Config
	s := apptest.New(t, func(c *config.Config) { cfg = *c })
	admin := s.Admin()
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("before", "viewer"), nil)
	s.Restart()
	admin.Want(http.StatusOK, "GET", "/api/v1/users", nil, nil)

	copied, err := store.Backup(t.Context(), cfg.DatabasePath(), cfg.BackupDir(), 3, time.Now(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", newUser("after", "viewer"), nil)
	if n := category(t, admin, "backups").Count; n != 1 {
		t.Errorf("%d backups listed", n)
	}
	s.Reconfigure(func(c *config.Config) { c.Data.Database = filepath.Clean(copied) })
	var users list[user]
	admin.Want(http.StatusOK, "GET", "/api/v1/users", nil, &users)
	for _, u := range users.Items {
		if u.Username == "after" {
			t.Error("the restored database has a user from after the backup")
		}
	}
	if len(users.Items) != 2 {
		t.Errorf("restored users: %+v", users.Items)
	}
}
