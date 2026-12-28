package db

import "encoding/json"

// encodeSet is a session set's stored form; an empty set is "".
func encodeSet[S ~map[string]E, E any](set S) string {
	if len(set) == 0 {
		return ""
	}
	b, err := json.Marshal(set)
	if err != nil {
		return ""
	}
	return string(b)
}

// removeFromSet drops id, or without one the oldest anonymous entry, or the oldest
// of all if none is anonymous.
func removeFromSet[S ~map[string]E, E any](set S, id string, oldest func(anonOnly bool) string) {
	if len(set) == 0 {
		return
	}
	if id != "" {
		delete(set, id)
		return
	}
	if anon := oldest(true); anon != "" {
		delete(set, anon)
		return
	}
	if victim := oldest(false); victim != "" {
		delete(set, victim)
	}
}
