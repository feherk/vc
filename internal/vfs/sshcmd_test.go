package vfs

import (
	"strings"
	"testing"

	"github.com/feherkaroly/vc/internal/config"
)

func TestSSHArgsDirect(t *testing.T) {
	got := strings.Join(sshArgs(config.ServerConfig{Protocol: "sftp", Host: "h", Port: 2222, User: "u"}), " ")
	want := "-o ConnectTimeout=10 -o ServerAliveInterval=30 -p 2222 -l u -s -- h sftp"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestSSHArgsVia(t *testing.T) {
	args := sshArgs(config.ServerConfig{Protocol: "sftp", Host: "h", User: "u", Via: "relay", KeyPath: "/k"})
	got := strings.Join(args, " ")
	want := "-o ConnectTimeout=10 -o ServerAliveInterval=30 -i /k -o IdentitiesOnly=yes -- relay " +
		"'ssh' '-o' 'BatchMode=yes' '-o' 'ConnectTimeout=10' '-o' 'ServerAliveInterval=30' '-l' 'u' '-s' '--' 'h' 'sftp'"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if !UsesSystemSSH(config.ServerConfig{Protocol: "sftp", Host: "h", Password: "p", Via: "relay"}) {
		t.Fatal("Via must force the system ssh")
	}
}

func TestShellQuote(t *testing.T) {
	if q := shellQuote("it's"); q != `'it'\''s'` {
		t.Fatalf("got %q", q)
	}
}

func TestSplitKeyPaths(t *testing.T) {
	got := SplitKeyPaths(" id_yk , ~/.ssh/id_yk_utazo;;/abs/key ,")
	want := []string{"id_yk", "~/.ssh/id_yk_utazo", "/abs/key"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q want %q", got, want)
	}
	if len(SplitKeyPaths("  ")) != 0 {
		t.Fatal("blank Key Path must give no keys")
	}
}

func TestKeyIndex(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	keys := []string{"id_yk", "/home/u/.ssh/id_yk_utazo"}
	for last, want := range map[string]int{
		"":                    0,
		"id_yk":               0,
		"id_yk_utazo":         1,
		"~/.ssh/id_yk_utazo":  1,
		"/home/u/.ssh/id_yk":  0,
		"/elsewhere/id_other": 0,
	} {
		if got := KeyIndex(keys, last); got != want {
			t.Errorf("KeyIndex(%q) = %d, want %d", last, got, want)
		}
	}
}

func TestSSHArgsSeveralKeys(t *testing.T) {
	// Normally the app picks one key first; a list still reaches ssh intact.
	got := strings.Join(sshArgs(config.ServerConfig{Protocol: "sftp", Host: "h", KeyPath: "/a, /b"}), " ")
	want := "-o ConnectTimeout=10 -o ServerAliveInterval=30 -i /a -i /b -o IdentitiesOnly=yes -s -- h sftp"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}
