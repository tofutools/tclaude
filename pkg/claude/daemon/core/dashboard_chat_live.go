package core

import (
	"sync"
)

const chatLiveMaxSubscribers = 256

// chatLiveHub wakes the open sockets. A socket that is still busy gets one
// wake for everything that happened meanwhile.
type chatLiveHub struct {
	sync.Mutex
	subs map[chan struct{}]struct{}
}

var ChatLive = &chatLiveHub{subs: map[chan struct{}]struct{}{}}

func (h *chatLiveHub) Subscribe() (wake chan struct{}, ok bool) {
	h.Lock()
	defer h.Unlock()
	if len(h.subs) >= chatLiveMaxSubscribers {
		return nil, false
	}
	wake = make(chan struct{}, 1)
	h.subs[wake] = struct{}{}
	return wake, true
}

func (h *chatLiveHub) Unsubscribe(wake chan struct{}) {
	h.Lock()
	defer h.Unlock()
	delete(h.subs, wake)
}

func (h *chatLiveHub) Publish() {
	h.Lock()
	defer h.Unlock()
	for wake := range h.subs {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}
