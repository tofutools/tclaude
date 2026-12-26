// chat-tab-new-task.js -- the Task board's own New task dialog, for a task that is made from
// a thread of the chat. It is loaded when somebody wants one.

import { h } from 'preact';
import { useMemo } from 'preact/hooks';
import htm from 'htm';
import { taskFrom } from './chat-tab-tasks.js';
import { NewTaskDialog } from './groups-taskboard-new.js';
import { assignableMembers } from './groups-taskboard.js';
import { taskboardApi } from './taskboard-actions.js';
import { taskboardContext, useTaskboardEntry } from './taskboard-context.js';

const html = htm.bind(h);

export function NewTask({ group, post, actions, onClose }) {
  const entry = useTaskboardEntry(group.name);
  const initial = useMemo(() => taskFrom(post), [post.id]);
  const api = useMemo(() => ({ ...taskboardApi, create: (name, task) => taskboardApi.create(name, { ...task, thread: post.id }) }), [post.id]);
  const onDone = ({ task }) => {
    void Promise.resolve(taskboardContext.refresh?.()).catch(() => {});
    // One that came from a tracker is not on the thread yet, and a list has no one task.
    if (!task) actions.notify('The tasks of a list are not on the thread: link those that belong to it.');
    else if (!task.threads?.length) void actions.linkTask(post.id, task, true);
  };
  return html`<${NewTaskDialog} group=${group} entry=${entry} api=${api} canAssign members=${assignableMembers(group)} initial=${initial} onClose=${onClose} onDone=${onDone} />`;
}
