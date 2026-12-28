package core

// IsManagedProfileRefusal reports a refusal managedProfileRefusal produces.
// It repeats on every firing until someone changes the profile, so callers
// record it as a failure and announce the first one.
func IsManagedProfileRefusal(kind string) bool {
	return kind == "profile_disabled" || kind == "profile_operator_only"
}
