package core

import (
	"regexp"
)

var DrawingBoardIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
