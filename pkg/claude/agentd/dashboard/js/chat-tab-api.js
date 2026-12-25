// chat-tab-api.js -- the chat's requests, as the operator (docs/chat.md).

import { requestJSON } from './request-json.js';

export const PAGE = 50;

const url = (path, params) => `/v1/chat/${path}?${new URLSearchParams(params)}`;

export function createChatAPI({ fetchImpl } = {}) {
  const get = (path, params = {}) => requestJSON(url(path, params), { fetchImpl });
  // A page is the newest one, the one before a post's number, or what changed
  // after a version.
  const page = ({ before, changedAfter } = {}) => ({
    limit: PAGE,
    ...(before !== undefined ? { before } : {}),
    ...(changedAfter !== undefined ? { changed_after: changedAfter } : {}),
  });
  return {
    channels: async () => (await get('channels')).channels || [],
    history: async (channel, at) => {
      const answer = await get('history', { channel, ...page(at) });
      return { ...answer, posts: answer.posts || [] };
    },
    thread: async (post, at) => {
      const answer = await get('threads', { post, ...page(at) });
      return { ...answer, posts: answer.replies || [] };
    },
  };
}
