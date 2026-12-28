package core

import (
	"crypto/sha256"
	"encoding/hex"
)

func ProcessSourceHash(source []byte) string {
	sum := sha256.Sum256(source)
	return hex.EncodeToString(sum[:])
}
