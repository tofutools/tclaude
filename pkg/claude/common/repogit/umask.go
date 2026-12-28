package repogit

import (
	"fmt"
	"strconv"
	"strings"
)

// sharedUmask is what core.sharedRepository means, as a umask; "" for nothing.
func sharedUmask(setting string) string {
	switch strings.ToLower(setting) {
	case "group", "true", "yes", "on", "1":
		return "u+rwx,g+rwx"
	case "all", "world", "everybody", "2":
		return "u+rwx,g+rwx,o+rx"
	}
	mode, err := strconv.ParseUint(setting, 8, 32)
	if err != nil || mode&0o600 != 0o600 || mode > 0o777 {
		return ""
	}
	mode &^= 0o002              // others don't write, whatever it says
	mode |= (mode & 0o444) >> 2 // who may read a folder may enter it
	return fmt.Sprintf("%03o", 0o777&^mode)
}
