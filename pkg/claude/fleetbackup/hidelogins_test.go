package fleetbackup_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
)

func TestHideLogins(t *testing.T) {
	for in, want := range map[string]string{
		"/mnt/backup-disk/tclaude":                            "/mnt/backup-disk/tclaude",
		"sftp:user@host:/srv/restic":                          "sftp:user@host:/srv/restic",
		"s3:https://s3.example.com/bucket":                    "s3:https://s3.example.com/bucket",
		"rest:https://user:pw@backup.example.com:8000/me/":    "rest:https://backup.example.com:8000/me/",
		"rest:https://user:p/w@x@backup.example.com/":         "rest:https://backup.example.com/",
		`Get "https://user:pw@host/config": refused`:          `Get "https://host/config": refused`,
		`rclone::sftp,host=h,user=u,pass="a,""b":path`:        `rclone::sftp,host=h,user=u,pass=…:path`,
		"rclone::s3,secret_access_key=abc,region=x:bucket":    "rclone::s3,secret_access_key=…,region=x:bucket",
		"rclone::azureblob,sas_url=\"https://h/c?sig=abc\":p": "rclone::azureblob,sas_url=…:p",
		"unable to access 'https://tok@git.example.com/r/'":   "unable to access 'https://git.example.com/r/'",
	} {
		assert.Equal(t, want, fleetbackup.HideLogins(in))
	}
}

func TestHideAddressLogin(t *testing.T) {
	assert.Equal(t, "rest:https://h/x", fleetbackup.HideAddressLogin("rest:https://me:hun ter2@h/x"))
	assert.Equal(t, "/mnt/my disk/x", fleetbackup.HideAddressLogin("/mnt/my disk/x"))
}
