//go:build !linux

package confine

// ShareLike is for Linux: elsewhere a confined program sets modes itself.
func (f *Folder) ShareLike(string, string, string) error { return nil }
