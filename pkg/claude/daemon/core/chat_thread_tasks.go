package core

// TaskboardThreadView is a chat thread that has a task.
type TaskboardThreadView struct {
	ID          string `json:"id"`
	Channel     string `json:"channel"`
	ChannelName string `json:"channel_name"`
	Title       string `json:"title,omitempty"`
	// Outside: the title is of a post that was written on another machine.
	Outside bool `json:"outside,omitempty"`
	Done    bool `json:"done,omitempty"`
	// Gone is "deleted" when its first post is.
	Gone string `json:"gone,omitempty"`
}
