package confine

import (
	"os"
	"strconv"
)

func init() { pretendVersion, _ = strconv.Atoi(os.Getenv("TCLAUDE_TEST_LANDLOCK")) }
