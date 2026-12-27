package main

import (
	"bytes"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-x/keyring"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

// The data directory and -dir may each be relative or absolute.
func TestBackupCommandPaths(t *testing.T) {
	for name, abs := range map[string]struct{ data, dir bool }{
		"relative data, relative dir": {},
		"relative data, absolute dir": {dir: true},
		"absolute data, relative dir": {data: true},
		"absolute data, absolute dir": {data: true, dir: true},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			t.Chdir(root)
			path := func(name string, abs bool) string {
				if abs {
					return filepath.Join(root, name)
				}
				return name
			}
			data, dir := path("data", abs.data), path("copies", abs.dir)
			t.Setenv(config.EnvPrefix+"_CONFIG", "")
			t.Setenv(config.EnvPrefix+"_DATA_DIR", data)
			t.Setenv(config.EnvPrefix+"_DATA_DATABASE", "")

			kw, err := keyring.NewLocalWrapper(keyring.GenerateKEK())
			if err != nil {
				t.Fatal(err)
			}
			st, err := store.Open(t.Context(), filepath.Join(data, config.Name+".db"), kw, slog.New(slog.DiscardHandler), nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })

			var out bytes.Buffer
			if err := backup(t.Context(), []string{"-dir", dir}, &out, io.Discard); err != nil {
				t.Fatal(err)
			}
			made := strings.TrimSpace(out.String())
			if filepath.Dir(made) != filepath.Join(root, "copies") {
				t.Errorf("the copy is %s", made)
			}
			if sound, err := store.CheckBackup(t.Context(), made); !sound || err != nil {
				t.Errorf("the copy does not check: %v", err)
			}
		})
	}
}
