package repogit

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSharedUmask(t *testing.T) {
	for setting, want := range map[string]string{"": "", "umask": "", "false": "", "0": "", "junk": "", "0400": "", "07777": "",
		"group": "u+rwx,g+rwx", "True": "u+rwx,g+rwx", "2": "u+rwx,g+rwx,o+rx",
		"0660": "007", "0640": "027", "0666": "002", "0600": "077"} {
		assert.Equal(t, want, sharedUmask(setting), setting)
	}
}
