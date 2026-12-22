//go:build !linux && !darwin

package session

import "time"

func readEnvWrapperScript(int) (string, bool) { return "", false }

func processStartedAt(int) (time.Time, bool) { return time.Time{}, false }
