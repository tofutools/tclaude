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
	var scratch string
	code := Run(func() int {
		scratch = os.Getenv("HOME")
		if IsAccountHome(scratch) {
			t.Error("the tests ran with the account's home")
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
