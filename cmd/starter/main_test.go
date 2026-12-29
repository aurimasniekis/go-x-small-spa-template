package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

// runCreateAdmin runs create-admin with a password on standard input.
func runCreateAdmin(t *testing.T, stdout io.Writer, args ...string) error {
	t.Helper()
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin := os.Stdin
	os.Stdin = in
	defer func() {
		os.Stdin = stdin
		_ = in.Close()
	}()
	if _, err := out.WriteString("correct horse battery staple\n"); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return createAdmin(t.Context(), args, stdout, io.Discard)
}

// The command line writes without a request.
func TestCreateAdmin(t *testing.T) {
	args := []string{"-data.dir", t.TempDir(), "-username", "root"}
	var said strings.Builder
	if err := runCreateAdmin(t, &said, args...); err != nil {
		t.Fatal(err)
	}
	if said.String() != "created administrator root\n" {
		t.Errorf("said %q", said.String())
	}
	if err := runCreateAdmin(t, io.Discard, args...); err == nil || err.Error() != `a user named "root" exists` {
		t.Errorf("a taken name: %v", err)
	}
}
