package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

func HomeMailID(parts ...string) string {
	raw, _ := json.Marshal(parts)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:16])
}
