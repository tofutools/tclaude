package core

// LinkReach is what a link needs beside its own settings to carry something.
type LinkReach struct {
	Trusted bool // the other machine is
	Group   bool // the group here is there, and not archived
	Shared  bool // that group is visible to the machine; only a link into it needs that
	Chat    bool // the chat is used across machines
}
