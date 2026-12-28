package core

import (
	"time"

	"github.com/gorilla/websocket"
)

const DrawingBoardLivePingEvery = 30 * time.Second

const DrawingBoardLiveReadWait = 2 * DrawingBoardLivePingEvery

const DrawingBoardLiveWriteWait = 10 * time.Second

// LiveSocketGone reads a socket that expects nothing from the browser but
// pongs, which is what notices that it has gone.
func LiveSocketGone(ws *websocket.Conn) <-chan struct{} {
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		_ = ws.SetReadDeadline(time.Now().Add(DrawingBoardLiveReadWait))
		ws.SetPongHandler(func(string) error { return ws.SetReadDeadline(time.Now().Add(DrawingBoardLiveReadWait)) })
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	}()
	return gone
}
