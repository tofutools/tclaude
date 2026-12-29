// chat-tab-composer.js -- the field at the bottom of a channel and of a thread:
// text, files (picked, dropped or pasted, attachment-intake.js), names, and
// asking somebody. What is written is kept by chat-tab-drafts.js.

import { h } from 'preact';
import { useContext, useEffect, useRef } from 'preact/hooks';
import htm from 'htm';
import { AgentCombobox } from './agent-picker.js';
import { formatAttachmentSize, middleCut } from './attachment-files.js';
import { AttachmentList, useAttachmentIntake } from './attachment-intake.js';
import { bothNames, calledHere } from './chat-tab-model.js';
import { FILE_LIMITS } from './chat-tab-drafts.js';
import { useField } from './chat-tab-focus.js';
import { NamesContext } from './chat-tab-names.js';
import { nothingIn, useRefusal } from './chat-tab-nothing.js';
import { Signs, useSigned } from './chat-tab-owner.js';
import { useOneLine } from './chat-tab-one-line.js';
import { ChatTextarea } from './chat-tab-textarea.js';
import { OfflineLine } from './chat-tab-offline.js';
import { peopleOrder } from './people-order.js';
import { useSteady } from './use-steady.js';
import { Activity } from './chat-tab-agents.js';
import { StuckBar } from './chat-tab-stuck.js';
import { ReplyBar, replying, stopReply } from './chat-tab-reply.js';
import { SpawnIcon } from './spawn-icon.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

// Composer writes to a channel, or with thread to that thread. members are the
// channel's agents: people to name (peopleOf), and whom to ask. onSend runs as a
// post is sent: it is shown, wherever the operator was reading. onUp is for the arrow up in the empty
// field: their last post is changed (PostList). limits are for its files. phone is the field
// on a phone: Enter starts a line there, there is a button for the camera, and what the agents
// do stands in the box. plain: words alone, and nobody to name or ask. On a computer that is below it, in a space that is always kept.
export function Composer({ at, place = '', focusNow = false, takeFocus = null, channel, thread = '', placeholder, people, members, actions, limits = FILE_LIMITS, drafts, picks = null, absent = null, offline = null, online = null, version = 0, shown = true, phone = false, about = null, onMembers = null, onSend = () => {}, onUp = null, onSpawn = null, plain = false }) {
  const draft = drafts.of(at).value;
  const { busy, error, asking } = draft;
  const root = useRef(null);
  const box = useRef(null);
  const picker = useRef(null);
  const camera = useRef(null);
  const sent = useRef(null); // the last post from here
  const change = (patch) => drafts.change(at, patch);
  const intake = useAttachmentIntake({
    attachments: draft.files, limits, revoke: false, busy: () => drafts.of(at).peek().busy, onReject: (why) => drafts.refuse(at, why),
    setAttachments: (update) => drafts.addFiles(at, update),
  });
  // "Something else…" at a question's options asks for words here.
  const words = picks?.words.value === at;
  useEffect(() => {
    if (!words) return;
    picks.words.value = '';
    box.current?.focus();
  }, [words]);
  // So does the answer to one post (chat-tab-reply.js).
  const replies = replying.value === at && !!draft.replyTo;
  useEffect(() => {
    if (!replies) return;
    replying.value = '';
    box.current?.focusEnd();
  }, [replies]);
  // One that was just started is there to be written in.
  useEffect(() => { if (focusNow) box.current?.focus(); }, []);
  // So is that of a channel that was opened (chat-tab-focus.js).
  useEffect(() => { if (takeFocus?.key && takeFocus.may()) box.current?.focusEnd(); }, [takeFocus?.key]);
  useField(root, () => box.current?.focus({ preventScroll: true }));
  // A file can be dropped anywhere on the pane.
  const handlers = useRef(null);
  handlers.current = intake.handlers;
  useEffect(() => {
    const pane = root.current?.closest('.chat-pane');
    if (!pane || !actions.takesFiles) return undefined;
    const on = Object.entries({ dragenter: 'onDragEnter', dragover: 'onDragOver', dragleave: 'onDragLeave', drop: 'onDrop' })
      .map(([type, name]) => [type, (event) => handlers.current[name](event)]);
    for (const [type, listener] of on) pane.addEventListener(type, listener);
    return () => { for (const [type, listener] of on) pane.removeEventListener(type, listener); };
  }, [actions.takesFiles]);

  const refusal = useRefusal(root);
  const signed = useSigned();
  // Whom to ask, in the order of all lists of people, and not another one while it is open.
  const steady = useSteady(asking, ({ agent_id: id }) => id);
  const names = useContext(NamesContext);
  const order = asking ? peopleOrder({ lately: names.lately(), group: names.group }) : null;
  const of = (member) => ({ id: member.agent_id, name: member.title || '', online: !!member.online, groups: member.groups });
  const asked = asking ? steady([...members].sort((a, b) => order(of(a), of(b)))) : [];
  const send = async () => {
    if (busy) return;
    const final = box.current?.final(draft.text) ?? draft.text;
    if (final !== draft.text) change({ text: final });
    const nothing = !draft.files.length && nothingIn(final, bothNames(people).map(({ name }) => name));
    if (nothing) {
      refusal.refuse(nothing);
      box.current?.focus();
      return;
    }
    onSend();
    const settled = await drafts.send(at, { channel, thread }, async (post) => {
      // A question that was dismissed here a moment ago is so before the words come.
      if (thread) await picks?.settle?.(thread);
      const answer = await actions.send(post);
      sent.current = answer;
      offline?.sent(place, answer);
      absent?.sent(answer.id, answer);
      return answer;
    }, limits);
    // The field went meanwhile, or is out of sight, and its error with it.
    if (!settled && (!root.current || root.current.offsetParent === null)) actions.notify(`Your post (${placeholder}) was not confirmed. It is still in its field.`, true);
    if (!root.current) return;
    // The Send button had the focus and was switched off.
    const { activeElement, body } = globalThis.document;
    if (!activeElement || activeElement === body || root.current.contains(activeElement)) box.current?.focus();
  };

  // The form for a new agent, with what is written here. "Ask" has no meaning for it.
  const spawn = () => {
    if (busy) return;
    const given = drafts.of(at).peek();
    void onSpawn({ text: box.current?.final(given.text) ?? given.text, files: given.files }, () => drafts.took(at, given));
  };

  const oneLine = useOneLine({ root, text: draft.text, busy, off: phone, under: draft.files.length > 0 || asking || !!error || !!draft.replyTo });
  const id = `chat-write-${at}`;
  const below = offline && html`<${OfflineLine} at=${at} channel=${channel} thread=${thread} draft=${draft} offline=${offline} online=${online} version=${version} shown=${shown} />`;
  const status = html`<div class="chat-below">${below}${about && html`<${Activity} about=${about} onMembers=${onMembers} bar=${phone} />`}</div>`;
  return html`${phone && about && html`<${StuckBar} about=${about} />`}<div ref=${root} class=${`chat-composer${oneLine ? ' chat-one-line' : ''}${intake.dragOver ? ' files-drag-over' : ''}`} onPaste=${actions.takesFiles ? intake.handlers.onPaste : null}>
    <${ReplyBar} to=${draft.replyTo} busy=${busy} onDrop=${() => { change(stopReply(draft)); box.current?.focus(); }} />
    <${ChatTextarea} id=${id} boxRef=${box} value=${draft.text} readOnly=${busy} people=${people} onSubmit=${send} onSpawn=${onSpawn && spawn} onUp=${onUp && (() => !draft.files.length && onUp(sent.current))} enterSends=${!phone}
      label=${placeholder} placeholder=${placeholder} onInput=${(text) => { refusal.clear(); change({ text }); }} />
    ${refusal.hint}
    ${draft.files.length > 0 && html`<${AttachmentList} attachments=${draft.files} remove=${intake.remove} busy=${busy} nameOf=${middleCut} />`}
    ${draft.sent && html`<div class="chat-sent-so-far"><progress max=${draft.sent.of || 1} value=${draft.sent.bytes} aria-label="Files sent" /><small>${formatAttachmentSize(draft.sent.bytes)} of ${formatAttachmentSize(draft.sent.of)} sent</small></div>`}
    ${asking && html`<div class="chat-ask"><span>Ask</span>
      <${AgentCombobox} short id=${`${id}-ask`} value=${draft.ask} agents=${asked.map((one) => ({ ...one, title: calledHere(one.agent_id, one.title) })).map((member) => (signed(member.agent_id) ? { ...member, note: html`<${Signs} id=${member.agent_id} /> ${member.note}` } : member))} disabled=${busy} ariaLabel="Whom to ask"
        placeholder="Who should answer?" emptyHint="No agents in this channel." onChange=${(ask) => change({ ask })} />
      <small>The thread waits for them until they answer.</small></div>`}
    ${error && html`<div class="ui-error" role="alert">${error}</div>`}
    ${phone && !about && below}
    <div class="chat-composer-tools">
      ${actions.takesFiles && html`<${Button} size="sm" disabled=${busy} title="Attach files. You can also paste or drop them here." onClick=${() => picker.current.click()}>＋<span class="chat-word"> File</span><//>
        <input ref=${picker} name="chat-files" type="file" multiple hidden aria-label="Files to attach"
          onChange=${(event) => { intake.add([...event.currentTarget.files]); event.currentTarget.value = ''; }} />`}
      ${phone && actions.takesFiles && html`<${Button} size="sm" disabled=${busy} title="Take a photo" aria-label="Take a photo" onClick=${() => camera.current.click()}>📷<//>
        <input ref=${camera} name="chat-photo" type="file" accept="image/*" capture="environment" hidden aria-label="Photo to attach"
          onChange=${(event) => { intake.add([...event.currentTarget.files]); event.currentTarget.value = ''; }} />`}
      ${!plain && html`<${Button} size="sm" disabled=${busy} title="Name somebody" aria-label="Name somebody" onClick=${() => box.current.mention()}>@<//>
      <${Button} size="sm" disabled=${busy} pressed=${asking} title="Ask one agent: the thread waits for their answer"
        onClick=${() => change({ asking: !asking, ask: '' })}>?<span class="chat-word"> Ask</span><//>`}
      <${Button} variant="primary" size="sm" class="chat-send" disabled=${busy} busy=${busy} aria-label=${busy ? 'Sending…' : null} title="Send (Enter). Ctrl+Enter or ⌘ Enter sends from a list or a quote too. Shift+Enter starts a new line." onClick=${send}>${busy && !oneLine ? 'Sending…' : 'Send'}<//>
      ${onSpawn && html`<${Button} size="sm" class="chat-spawn-with" disabled=${busy} title="Start a new agent with this (Ctrl+Shift+Enter or ⌘ Shift+Enter). It opens the form first." onClick=${spawn}><${SpawnIcon} /><span class="chat-spawn-word">Spawn</span><//>`}
    </div>
    ${phone && about && status}
  </div>${!phone && status}`;
}
