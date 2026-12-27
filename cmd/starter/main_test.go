package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

// The command line writes without a request.
func TestCreateAdmin(t *testing.T) {
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin := os.Stdin
	os.Stdin = in
	t.Cleanup(func() {
		os.Stdin = stdin
		_ = in.Close()
	})
	if _, err := out.WriteString("correct horse battery staple\n"); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	var said strings.Builder
	if err := createAdmin(t.Context(), []string{"-data.dir", t.TempDir(), "-username", "root"}, &said, io.Discard); err != nil {
		t.Fatal(err)
	}
	if said.String() != "created administrator root\n" {
		t.Errorf("said %q", said.String())
	}
}
