package core

import (
	"time"
)

// PushClock is the sender's clock; tests pin it.
var PushClock = time.Now
