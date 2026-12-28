package core

import (
	"regexp"
)

var DrawingBoardIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// DrawingBoardExportBodyLimit bounds the request for an export of a drawing board.
const DrawingBoardExportBodyLimit = 256 << 10
