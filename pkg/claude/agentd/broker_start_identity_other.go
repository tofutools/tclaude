//go:build !linux && !darwin

package agentd

import (
	"errors"
	"time"
)

func readBrokerProcessStart(int) (string, time.Time, error) {
	return "", time.Time{}, errors.New("process start identity unsupported")
}
