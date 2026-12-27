package testhome

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSameDirKnowsAnotherNameOfIt(t *testing.T) {
	home := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	for _, same := range []string{home, home + "/", alias} {
		if !sameDir(same, home) {
			t.Errorf("%s is %s", same, home)
		}
	}
	// A temporary folder can lie in the account's home.
	inside := filepath.Join(home, "tmp")
	if err := os.Mkdir(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"", inside, filepath.Dir(home), filepath.Join(home, "missing")} {
		if sameDir(other, home) {
			t.Errorf("%q is not %s", other, home)
		}
	}
	if sameDir("", "") {
		t.Error("an account without a known home refuses nothing")
	}
}

func TestRefuseOnlyTheAccountsHome(t *testing.T) {
	Refuse(t.TempDir())
	if accountHome() == "" {
		t.Skip("the account has no home in the user database")
	}
	defer func() {
		if recover() == nil {
			t.Error("the account's home was not refused")
		}
	}()
	Refuse(accountHome())
}

func TestAtLoadGivesNoFolderOfTheAccount(t *testing.T) {
	if accountHome() == "" {
		t.Skip("the account has no home in the user database")
	}
	dir := func() string { return filepath.Join(os.Getenv("HOME"), "data") }
	t.Setenv("HOME", accountHome())
	if err := os.MkdirAll(AtLoad(dir), 0o700); err == nil {
		t.Error("a folder could be made there")
	}
	own := t.TempDir()
	t.Setenv("HOME", own)
	if got := AtLoad(dir); got != filepath.Join(own, "data") {
		t.Errorf("got %q", got)
	}
}

func TestRunHasAHomeOfItsOwn(t *testing.T) {
	if accountHome() == "" {
		t.Skip("the account has no home in the user database")
	}
	for _, name := range []string{"HOME", "GOPATH", "GOCACHE", "GOENV"} {
		t.Setenv(name, "") // put back after the test
	}
	t.Setenv("HOME", accountHome())
	t.Setenv("GOENV", filepath.Join(t.TempDir(), "none")) // not what the account has set
	t.Setenv("TCLAUDE_AGENTD_SOCKET", "/run/live.sock")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(accountHome(), ".claude"))
	var scratch string
	code := Run(func() int {
		scratch = os.Getenv("HOME")
		if IsAccountHome(scratch) {
			t.Error("the tests ran with the account's home")
		}
		if before, err := Before(); err != nil || before != accountHome() {
			t.Errorf("Before() = %q, %v", before, err)
		}
		if got := os.Getenv("TCLAUDE_AGENTD_SOCKET") + os.Getenv("CLAUDE_CONFIG_DIR"); got != "" {
			t.Errorf("still leads to the account: %q", got)
		}
		if got, want := os.Getenv("GOPATH"), filepath.Join(accountHome(), "go"); got != want {
			t.Errorf("GOPATH = %q, want %q", got, want)
		}
		return 7
	})
	if code != 7 {
		t.Errorf("code = %d", code)
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Errorf("the scratch home is still there: %v", err)
	}

	own := t.TempDir()
	t.Setenv("HOME", own)
	Run(func() int {
		if got := os.Getenv("HOME"); got != own {
			t.Errorf("a helper lost the HOME of its test: %q", got)
		}
		return 0
	})
}

func TestKeepGoLeavesWhatGoEnvHasSet(t *testing.T) {
	home := t.TempDir()
	env := filepath.Join(home, "goenv")
	if err := os.WriteFile(env, []byte("GOFLAGS=-trimpath\nGOCACHE=/fast/cache\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOENV", env)
	t.Setenv("GOCACHE", "")
	t.Setenv("GOPATH", "")
	keepGo(home)
	if got := os.Getenv("GOCACHE"); got != "" {
		t.Errorf("GOCACHE = %q goes before what go env -w has set", got)
	}
	if got, want := os.Getenv("GOPATH"), filepath.Join(home, "go"); got != want {
		t.Errorf("GOPATH = %q, want %q", got, want)
	}
}
