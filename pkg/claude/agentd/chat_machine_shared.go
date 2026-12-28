package agentd

import (
	"context"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"net/http"
	"slices"
	"sync"
	"time"
)

// What the operator reads on linked machines. Several windows and a phone read the same at the same
// time, and a machine lets this one read only so often in all. Agents ask each for themselves.

var (
	// chatSharedFor is how long an answer is given to who asks for the same.
	chatSharedFor = 5 * time.Second
	// chatSharedMost is how many answers are kept, and chatSharedBytes how long one can be.
	chatSharedMost, chatSharedBytes = 64, 1 << 20
)

// chatLastListMost is how many channels of a group are kept for when its machine is silent.
const chatLastListMost = 500

type chatSharedKey struct{ peer, uri string }

type chatSharedRead struct {
	done  chan struct{} // closed once reply, err and at are there
	reply core.FedPeerViewReply
	err   error
	at    time.Time
}

var chatSharedReads = struct {
	sync.Mutex
	reads map[chatSharedKey]*chatSharedRead
}{reads: map[chatSharedKey]*chatSharedRead{}}

// chatSharedRun starts a shared reading.
var chatSharedRun = goBackground

// askShared is do for the operator's readings: who asks for what is being read just now, or was read
// a moment ago, gets that answer. Whether a link still opens it was asked before, for each.
func (c chatMachineCall) askShared(ctx context.Context) (core.FedPeerViewReply, error) {
	key := chatSharedKey{c.peer.InstanceID, c.req.URI}
	chatSharedReads.Lock()
	read := chatSharedReads.reads[key]
	if read != nil {
		select {
		case <-read.done:
			if core.NoticeNow().Sub(read.at) >= chatSharedFor {
				read = nil
			}
		default:
		}
	}
	if err := ctx.Err(); read == nil && err != nil {
		chatSharedReads.Unlock()
		return core.FedPeerViewReply{}, err // nobody would wait for it
	}
	if read == nil {
		read = &chatSharedRead{done: make(chan struct{})}
		chatSharedReads.reads[key] = read
		// It goes on when the first who asked is gone: others may wait for it.
		chatSharedRun(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), chatMachineWait)
			defer cancel()
			read.reply, read.err = askChatMachine(ctx, c.peer, c.req)
			read.at = core.NoticeNow()
			settleChatShared(key, read)
		})
	}
	chatSharedReads.Unlock()
	select {
	case <-read.done:
		return read.reply, read.err
	case <-ctx.Done():
		return core.FedPeerViewReply{}, ctx.Err()
	}
}

// settleChatShared gives the answer to who waits, and keeps it when it is one to keep.
func settleChatShared(key chatSharedKey, read *chatSharedRead) {
	chatSharedReads.Lock()
	defer chatSharedReads.Unlock()
	close(read.done)
	if chatSharedReads.reads[key] != read {
		return // something was written there meanwhile
	}
	if read.err != nil || read.reply.Status != http.StatusOK || len(read.reply.Body) > chatSharedBytes || len(chatSharedReads.reads) > chatSharedMost {
		delete(chatSharedReads.reads, key)
		return
	}
	core.NoticeAfter(chatSharedFor, func() {
		chatSharedReads.Lock()
		defer chatSharedReads.Unlock()
		if chatSharedReads.reads[key] == read {
			delete(chatSharedReads.reads, key)
		}
	})
}

// forgetChatShared: the operator wrote something there, so what was read before is old.
func forgetChatShared(peer string) {
	chatSharedReads.Lock()
	defer chatSharedReads.Unlock()
	for key := range chatSharedReads.reads {
		if key.peer == peer {
			delete(chatSharedReads.reads, key)
		}
	}
}

// chatLastList is what a machine said last of a group's channels.
type chatLastList struct {
	channels []chatChannelJSON
	at       time.Time
}

type chatGroupKey struct{ peer, group string }

// chatLastLists are for the operator alone, and in memory.
var chatLastLists = struct {
	sync.Mutex
	of map[chatGroupKey]chatLastList
}{of: map[chatGroupKey]chatLastList{}}

func (g chatGroupThere) key() chatGroupKey { return chatGroupKey{g.peer.InstanceID, g.id} }

// keepChatLastList keeps the group's channels as its machine gave them, just now or for another
// window up to chatSharedFor ago. A list that is too long to keep leaves none.
func keepChatLastList(g chatGroupThere, reply core.FedPeerViewReply, channels []chatChannelJSON) {
	if len(reply.Body) > chatSharedBytes {
		channels = nil
	}
	chatLastLists.Lock()
	defer chatLastLists.Unlock()
	chatLastLists.of[g.key()] = chatLastList{channels: slices.Clone(channels[:min(len(channels), chatLastListMost)]), at: core.NoticeNow()}
}

// lastChatListOf is the last list of a group whose machine gave none now. One that opens nothing any
// more is forgotten.
func lastChatListOf(g chatGroupThere, err error) chatLastList {
	chatLastLists.Lock()
	defer chatLastLists.Unlock()
	if chatIsNotFound(err) {
		delete(chatLastLists.of, g.key())
	}
	return chatLastLists.of[g.key()]
}

// forgetChatLastListsBut drops those of groups that no link opens to the operator now.
func forgetChatLastListsBut(groups []chatGroupThere) {
	open := map[chatGroupKey]bool{}
	for _, g := range groups {
		open[g.key()] = true
	}
	chatLastLists.Lock()
	defer chatLastLists.Unlock()
	for key := range chatLastLists.of {
		if !open[key] {
			delete(chatLastLists.of, key)
		}
	}
}

// do sends the request.
func (c chatMachineCall) do(ctx context.Context) (core.FedPeerViewReply, error) {
	if c.as != nil {
		return askChatMachine(withPeerViewPrincipal(ctx, c.as), c.peer, c.req)
	}
	if c.req.Method == http.MethodGet {
		return c.askShared(ctx)
	}
	// Also when no answer comes: it may have arrived.
	defer forgetChatShared(c.peer.InstanceID)
	return askChatMachine(ctx, c.peer, c.req)
}
