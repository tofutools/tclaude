// chat-tab-live.js -- the Chat tab's connection to GET /api/chat/live. It says
// which channels have a new version and never what was written; whoever listens
// reads the rest. While there is no connection, `isOpen` is false and the tab
// asks for the channel list instead (chat-tab-state.js).

const RETRY_MS = 1000;
const RETRY_MAX_MS = 30000;

export function createChatLive({ win = globalThis, WebSocketCtor = win.WebSocket, onChange, timers = win }) {
  let socket = null;
  let retry = null;
  let delay = RETRY_MS;
  let wanted = false;
  let open = false;

  const connect = () => {
    retry = null;
    if (!wanted || socket || !WebSocketCtor) return;
    const scheme = win.location?.protocol === 'https:' ? 'wss:' : 'ws:';
    let mine;
    try {
      mine = new WebSocketCtor(`${scheme}//${win.location.host}/api/chat/live`);
    } catch {
      return;
    }
    socket = mine;
    mine.onopen = () => { if (socket === mine) { open = true; delay = RETRY_MS; } };
    mine.onmessage = (event) => {
      if (socket !== mine) return;
      let message = null;
      try { message = JSON.parse(event.data); } catch { return; }
      if (message?.type === 'changed') onChange({ versions: message.channels || {}, gone: message.gone || [], tasks: message.tasks || [], allTasks: !!message.all_tasks });
    };
    mine.onclose = () => {
      if (socket !== mine) return;
      socket = null;
      open = false;
      if (!wanted) return;
      retry = timers.setTimeout(connect, delay);
      delay = Math.min(delay * 2, RETRY_MAX_MS);
    };
  };

  return {
    isOpen: () => open,
    start() {
      if (wanted) return;
      wanted = true;
      delay = RETRY_MS;
      connect();
    },
    stop() {
      wanted = false;
      open = false;
      if (retry !== null) timers.clearTimeout(retry);
      retry = null;
      const old = socket;
      socket = null;
      old?.close();
    },
  };
}
