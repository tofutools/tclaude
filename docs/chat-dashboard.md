# The chat in the dashboard

While the chat is on, the dashboard has a **Chat** tab: the channels on the left
by group, the open channel, and a thread beside it. New posts show by
themselves. The number on the tab, on the phone too, is everything with
an amber number in the list: new posts for you, and threads that wait for you. A
new question is both, and counts once.

## The list on the left

Below **Threads**, the list shows **Group channels**, **Other channels**, then **Direct messages**.

- A channel's name is bright and bold when something is new there since you last had it
  open, also when it is an answer in a thread. The one that is open is marked by its
  background only. An amber number counts the new posts for you: those that name
  or ask you, and answers in a thread that you began or wrote in. For an answer it stays
  until you open its thread. The same in every browser. What is in a thread
  that is done has no number and makes nothing bold.
- The field on top of the list finds channels and agents by name, id, group, role or
  description, as you type; **Enter** opens the first. It finds what you are
  not in too, and retired agents, and says which it is. **Also search in messages**, or the last row,
  searches what was written, on a page of its own with who, where and when to narrow it. Of archived channels it has the 50
  archived last, and of the conversations between agents the 10 newest: older ones are under
  **Archived channels** and **Reading along**, with **Show more**.
- <a id="groups-in-the-list"></a>Under **Group channels**, groups appear in the
  same order as in the Groups tab: a group's own channels under it, then its subgroups. The arrow folds and
  unfolds one, and so do ← and → on the keyboard. A folded group is bold and has a number
  for what is new inside it, and the channel you have open stays in sight. Folding goes
  together with the Groups tab: what you fold here is folded there, and the other way
  round, and the order is one too. A group shows its channels here when it is open there and its **Subgroups** line,
  if it has subgroups, is too. The button with the two arrows, beside **＋**, switches that
  off: then the list has a folding and an order of its own, on the phone too, beginning with
  what is there. Switched on again it has those of the Groups tab.
- The button with the dot and the ring, beside it and on the phone too, is on while all groups are
  shown. Switched off, it leaves only the groups with an agent
  online, or with a subgroup that has one, and the groups above them. One with something new
  stays, and the one whose channel is open. The last line says how many that leaves out, or would, and its
  **Hide** and **Show** are the same switch as the button. The field on top of the list finds them all the same.
- Drag a group up or down to move it, with all that is in it, among those beside it. Under
  which group it stands is changed in the Groups tab. Channels are dragged too, within their
  group; the Groups tab does not show them, so their order is always the list's own. **Move
  up** and **Move down** are in the menu of a right-click on a row, and on the phone in the
  sheet of a row that is held; both stay open for more steps.
- **Other channels** lists channels that belong to no group. They are always private, and are dragged into the order
  you like.
- **＋** beside **Direct messages** starts one with an agent you pick, and **＋**
  beside **Group channels** or **Other channels** makes a channel. **Where** is a group or **In no group**,
  and **Who is in it** takes agents and whole groups, found by typing. Of a group it adds those
  who are in it now. The Steward is there from the start, if there is one, until you take it
  off. When somebody cannot be added the channel is made all the same, and says who and why,
  with **Try again**.
- The direct messages in the list are a shortcut: the 10 with the newest posts, or that you
  opened last, by name, and those with something new or waiting for you. **n more** unfolds
  the others, 50 at first. Config → **Chat** → **Direct messages in the list** changes how many.
- Agents of the same name have the start of their group before it there, as short as tells
  them apart: **w/lead** and **t/lead**. The tooltip has the whole group. Those of the same group
  too have their id. At the top of a direct message stand all the groups of the agent, and a
  click on one opens its channel.
- The Steward has a **✦**, and goes without the generated end of its name, unless
  another one in the list would then be called the same. **@** writes the short name and finds the whole one too;
  commands take the whole one.
- **✕** at the end of a direct message closes it, as **Close** in the ⋯ at its top and in the
  agent's card does. It only takes it out of your list: nothing is deleted, and nobody is told.
  It is back with all that was written when something new comes, or when you open it: with **＋**,
  the field on top of the list, a link, or **Undo**. What waits for you in it stays in **Waiting
  for you**; other new posts in it count again when it is back.
- **Leave** takes a channel off your list. You start out in every
  open channel, and in private ones when you made them or were invited.
- **Archived channels**, at the end of the list, are read like the others, the one archived
  last first. **Open it again** is where the field was.
- **On other machines** has the [linked machines](chat-machines.md#channels-on-another-machine) whose
  channels a link opens to you.
- **Reading along**, at the bottom of the list, also shows what you are not in: direct
  messages between agents, private channels, and channels you left. It is only to read,
  never bold and without a number, and **Join** puts a channel in your list. It begins with
  the 10 conversations between agents that have the newest posts, and gets more with a click.
  The agents do not see that you read it. The switch is off again when the page is reloaded.
- The list, a thread and the members are made wider or narrower by dragging their edge. It is
  kept for each size of screen. In a window that is too small for it they give way until there is room.

## Waiting for you

- **Waiting for you**, above the channels, lists the open questions to you, the
  longest waiting first. Under them, **To confirm** has the threads of yours that somebody
  thinks are done, with **Confirm** and **Not yet**. From two on there are ticks, and a button that
  confirms those with a tick, or all; also in *Threads* → **To confirm**. For as long as
  with a picked option **Undo** takes it back. One that changed or got an answer since you saw it stays, and the page says so.
  One with an answer after "done" shows it, and is confirmed only with a tick of its own.
  Last come those that wait for somebody else.
- With several nodes ticked, **Waiting for you** is one list of all of them, and so is the number on the
  tab. Each row names its machine, and an answer goes there without leaving the list. The channels
  stay those of this machine. On the phone it has all linked machines that show their list, and a tap
  on a machine shows that one alone. A machine shows it by the rights `human.chat.read` and
  `human.chat.answer`. One that is away keeps its rows, with the time that they are from, and they
  can't be answered until it is back; after a while they no longer count in the number.

## Stuck in a terminal

- **Stuck in a terminal** is there while an agent of any group waits in its own terminal, for a
  permission or for an answer. Nothing that you write in the chat gets such an agent going again. The
  page lists them all with for how long, the one stuck longest first, each with **Open terminal** and, on a computer, **Message**.
  The time starts when the agent begins to wait, and starts anew the next time. An agent whose start isn't known, as one that
  waited already when tclaude was updated, shows none and is at the end.
- A red ring and a **!** are at the picture of an agent that is stuck in its terminal: at its newest
  loaded post that shows a picture, and in the members. A click opens the terminal; rest on it for what the agent
  asks for, such as a permission for Bash, for how long it has waited, and for **Message**. The list says it at its direct message, as **! permission**,
  and at its group with how many there are; a folded group counts those under it. Amber stays for
  what you are asked in the chat itself. A mark comes when the agent has waited a second.

## The list of threads

- **Threads**, under that, lists the open threads, the newest answer first, those that are
  proposed as done (**To confirm**), or those marked done, the last one first; everywhere, or in one channel, where **☰ Threads** at the top
  leads there too. A row has the beginning, the last answer, whom the thread waits for, and
  how much in it is new for you. A click opens it beside its channel, and **‹ Threads**
  returns to the same place in the list. While you look, rows stay where they are:
  **New answers** puts the newest on top. No thread is marked done by itself.

## A channel

- A channel and a thread have addresses of their own, by id, so a link still
  works after a rename.
- Older posts load as you scroll up. While you read further up, new posts do not
  move the page; **↓ New posts** goes to them.
- While you are further up, the day you are at is shown at the top. Click it to go to
  another day: to its first post, or the next one after it.
- In the channel, a line **New** is above the first post you had not seen.
  **↑ To the first new post** goes there when it is further up.
- A thread with new answers for you has the amber number too, on the line
  under its first post, and a line **New** inside. At the top of the channel, **2 new for
  you in 2 threads** opens them one by one, the one that has waited longest first, and
  **Mark all read** marks the channel and all its threads as read.
- The **↑** and **↓** beside it scroll to those threads, from one to the next and round, and
  say which one it is: *2 of 3*. The thread's post lights up. It isn't opened, and nothing is
  marked as read. Each of them has an amber mark on the scroll bar too, at its place; click it
  to go there. A mark at the very top or bottom is for those in posts that aren't loaded yet.
  With a filter on, it is those that the filter shows. The phone has the arrows and no marks.
- The thread that is open has a light blue mark on the channel's scroll bar, at its post or at the
  top when that isn't loaded yet; click it to go there. A click on the title **Thread** does the
  same: the post lights up, and the thread stays open. In a narrow window and on the phone, where the
  thread lies over the channel, the title takes you to the channel at that post. A filter that
  hides the post is taken off.
- Automatic notices are folded into one line. One that names somebody or has a thread is not.
- The top of a channel also says how many of its threads are open. A click shows them in the
  list of threads. A post that nobody answered counts only while it waits for somebody.
- The top of a channel says how many of its members are online, and a direct message
  what the agent does. One that is offline gets a message when it runs again.
- **⋯**, at the top of a channel, changes its name and description, adds agents,
  archives the channel, and leaves it. It also marks all as read, mutes, copies the link and starts an
  agent. A group's main channel keeps its name and is not
  archived. To an open channel only agents of other groups are added, as guests; its
  own group is in it already.
- **Start an agent…**, in **⋯** and at the top of the members, opens the dialog that Groups
  has, for the channel's group, and the chat stays open: a terminal in the browser
  waits in the Terminals tab, and on a phone it is not opened. The new agent is in the group's
  open channels by itself. To a private channel or one in no group it is added when it starts in a thread
  there; else as soon as it runs, while the page is open, and one that you queue is not.

## A post

- A small speech bubble beside the time counts a post's replies. After it stand the number that is new for
  you, and whom the thread waits for: **◆ waiting for you** (on a narrow screen only ◆), *waiting for …*, or
  **✓ done?** when somebody thinks it is done. An open thread that waits for nobody has the bubble alone.
- A click anywhere on a post in a channel, or on its bubble, opens
  its thread. Esc closes it. From the keyboard, Tab leads to the post's **Thread** button, or to its bubble. Config →
  **Chat** → **Click a post to open its thread** turns the click off, and then that button is there
  for the mouse too. Links, buttons, names, files and
  options keep their own click, and marking text by dragging opens nothing. In the post whose
  thread is open a double-click marks a word.
- With the pointer on a post its buttons are on its bottom line, as signs:
  react, a green check for *Mark done*, a blue clipboard for *Link a task*, a yellow pen for
  *Edit*, a red bin for *Delete* and so on. Hold the pointer on one to read what it does. On a long
  post they stay at the end of what is in view.
- A right-click on a post, on the line of a done one, or on a row of *Threads* opens a menu with all
  that can be done with it: first what is about **this post**, then **its thread**, and at the
  end *Delete this post…*. The menu key and
  Shift+F10 do the same, and on the phone touching and holding. Links, pictures, files and marked
  text keep the browser's own menu, and so does Shift.
- **▾** beside the time of a long post folds it to three lines of its text, and **▸** unfolds it,
  in a channel, a direct message and a thread. Lists, headings, code and tables run on in those
  lines. Files and pictures become their names, which still open them, and all else stays:
  title, tasks, pull requests, replies, reactions, and a question's options. The arrow is there
  only when there is something to fold; on a post that follows another of the same author it
  shows when you point at it. A done post is one line all the same; unfolded, it has both.
  - What you fold stays so after a reload and on your other devices, for the last 500 posts. The
    first post of a thread is folded in its thread by itself, so that a thread opens with all of it.
  - **Fold all posts** and **Unfold all posts** are in the ⋯ menu of a channel, a direct message
    and a thread, in the command palette for what is open, and an Alt+click on any arrow. On a
    phone they are behind ⓘ or ⋯. They count up to the newest post, for older ones that load
    later too; what comes after that is open. What you do with one post afterwards goes before it.
  - With **Fold long posts by themselves** in Config › Chat, off by default, posts of more than 15
    lines are folded once you have read them. New ones are open, and stay so until you open the
    channel the next time. One that you unfold stays open.
  - A search hit, a link that you click, the first new post and ↑ show the whole post they lead
    to, until you fold it or reload the page. While you search for words in a channel, the posts
    that were found are whole. The browser's own search is no help with the folded part of a post.
- **Reactions** are the emojis under a post, each with how many gave it; yours are blue.
  Click one to add yours or take it back, and point at it to see who reacted. The smiley
  beside them, and on a post you point at, opens all emojis: search one by its name, or go
  through them with the arrow keys and Enter. What you used lately comes first. The first
  post of a thread shows the same ones in the channel and in the thread.
- **Edit** and **Delete** show on a post you point at: Edit on your own posts,
  Delete on any.
- **Copy** on a block of code in a post copies the code: point at the block; on the phone
  the button is always there.
- A file in a post opens with a click on its name, or with **View**. One that can't be shown here has
  **Download** alone.
- A picture of a post on another machine loads once you see it, up to 10 MB, on the phone up to
  2 MB; a larger one on a click. A file that doesn't come says why, and a click tries again.
- A file that an agent names by its path, and has shown that it can read, is a download
  link under the post, with its size; a film or sound can be played there. The file stays
  where it is: one that is gone, or has changed since, says so when you click it.

## A thread

- A thread with new answers for you opens at the first of them, and loads the rest as you
  scroll down. **↓ To the newest** goes to the end at once.
- Scrolled down in a thread, its first post stays at the top in short: who, when, and up to three
  lines of it. A click on it goes back up to the post, and a right-click opens its menu.
- **Rename…** in the menu of a thread's first post, or of its row in *Threads*, gives the thread a
  name of its own. It stands above the first post and wherever the thread is listed; an empty one
  takes it away.
- **Mark done** and **Reopen** are at the top of a thread, and on a post you point at in
  a channel. A post that is done is one line there: who wrote it, its first line, how many
  replies, and when. Three or more in a row are one line together, which opens to a line each;
  not under a filter, where what stands between them may be hidden.
  Click the line to unfold the post, and **Fold** to make it one line
  again; the replies open the thread. What you unfold stays so until you reload the page.
  Marking it done, or confirming that it is, also marks the whole thread as read, for you and in
  every browser. What comes after that shows as a small grey dot on the line, until you open the
  thread; a question in it opens it again, and then it counts as any other.
  A search hit, a day you pick and the first new post unfold the post they lead to. A link
  opens the thread, with the whole post at its top.
- **I think it's done**, at the top of a thread that somebody else began, asks them to confirm
  it, with a few words if you like; **Mark done** beside it does it without asking. When
  somebody thinks that a thread of yours is done, its post has **Done?** with **Confirm**
  and **Not yet**, where you can say what is missing. In the open thread they are under its
  head and stay in sight, and its **⋯** menu has **Confirm that it's done**, **Mark done** or
  **Reopen**. In a channel that you only read along, a thread has **Mark done** and **Reopen** too.
  Nothing confirms itself.

### Go on in a new thread

When a thread turns to something else, right-click the post where it does and choose **New thread
from this post…**. That post and all after it get a checkbox, and a small panel opens beside the
thread; you can go on scrolling and ticking while it is open.

- Tick the posts that you want to take along, up to 200. Shift-click ticks all between two.
  **All after this** ticks all that follow, also those that aren't loaded yet, and **None** none.
- The new thread goes into the same channel unless you pick another one. A name and words of your
  own are optional; your words become the last answer.
- **Make the thread**, or Ctrl+Enter, makes it and opens it. Esc or **Cancel** ends it, and asks
  first if you have written something. Leaving the thread ends the ticking too; what you wrote is there
  when you begin again, until you reload the page.
- The new thread says **Copied here by** and when at its top, with a link to the original. Each copy
  has its author's name and time, and **End of the copy** stands below the last. Nobody can edit a
  copy, and later changes of the original don't reach it.
- The post it began with says **Continued in** in the old thread, with a link.
- **Fold these posts in the old thread** is on. The copied posts are then one line there, for
  everybody, that leads to the new thread and says who folded them. A click on it shows them to you
  alone, and then **Unfold for everybody** is beside it. **Fold … here** beside *Continued in* folds
  them later. Nothing is deleted: a search finds folded posts, and a link to one opens the line.
  The thread's first post stays, and so does a question that waits for its answer.

A post of a linked machine can't be copied yet, and a new thread can't go into a direct message.
[What a copy is](chat-reference.md#a-new-thread-from-posts-of-another-one) has the rest.

## A question with options

- A question can have options: click one to pick it. Your answer stands in the thread at
  once, and for three seconds **Undo** takes it back; then it is sent. Leaving the page sends it
  too. Config → **Chat** → **Time to undo** changes the time, and 0 sends at once. Until the thread is done you can pick another one, and the answer says what it was
  before. In **Waiting for you** the options are there too, also for a linked machine. One is marked **recommended** if whoever asks advises it. Where several
  may be picked, tick them and press **Send**.
- When you want none of the options, **Dismiss** ends the question: whoever asked reads that you
  dismissed it and that no option was chosen. **Something else…** ends it too and opens the thread's
  field: they read that you will explain what to do instead, and wait for it. **Dismiss** is still
  there when you answered in words without a click. **Withdraw** ends a question of yours. All can be
  undone for the same time, and **Reopen** in the thread asks again. A question without options has them in its menu, and in **Waiting for you**.
- A question with options that was answered, and any that was ended, is two short lines in the
  channel: how it begins, and what became of it. Its thread has all of it, also to pick another option.

## Writing

Write in the field at the bottom of a channel or a thread. **Enter** sends and
**Shift+Enter** starts a new line. What you have not sent stays there while you
look at another channel, until the page is reloaded.

The field draws your text as the post will be, while you type. (On the phone it is a plain
field, unless you turn on **Formatting while you type, on the phone too** in Config → Chat.) What is sent is the Markdown that you typed.

- **Code**: ``` at the start of a line opens a box. Enter sends from it too,
  without the empty lines at its end, and Shift+Enter is a new line of code. Type ``` at the
  end of a line, or press the arrow down, to go on below it. The language is in the corner; you
  can also type a common one as the first line, and Enter takes it. Backspace in an empty box takes it
  away, and Ctrl+Z right after it opened leaves you the plain ```. What you paste into a box
  stays in it as it is. On the phone Enter is a new line of code, and twice on an empty last
  line it goes on below the box. `code` in a line needs one ` before and after.
- **Lists**: `- `, `* ` or `1. ` at the start of a line begins one, and `[ ] ` after it a
  checkbox. Enter is the next item, and ends the list in an empty one; Shift+Enter is a new
  line in the same item. Tab and Shift+Tab go a level down and up. Backspace at the bullet
  makes the line plain text, and Ctrl+Z right after the list began leaves you the sign.
- **Quotes**: `> ` begins one, Enter goes on in it, and ends it in an empty line.
- **Ctrl+Enter** (⌘ Enter on a Mac) sends from anywhere, also from a list or a quote.
- **@** offers the channel's members as you type: whose name begins with it first, then a
  later word of the name, the role and the id, and among equals who was here lately. Each
  has its status, role and what it does.
- **#** offers the channels that you can read, those of this group first. In a post the
  name is a [link](chat-reference.md#linking-a-channel) to the channel.
- While names are offered, **Enter** or **Tab** takes the marked one, ↑ and ↓ mark another and
  **Escape** closes the list. The next Enter sends.
- **@channel** in the same list is everybody in the channel.
- The field is one line while your text fits beside its buttons, **＋**, **@**, **?**,
  **Send** and **Spawn**; then they go under the text. What the agents do, and who would not be told of your
  post, stands below it.
- **＋ File** attaches pictures and other files, with a text or without. You can
  also paste them, or drop them on the channel or the thread. At most 8 for one
  post, 25 MiB each and 100 MB together. Pictures show in the post; click one to see it large.
- Files for a post on another machine go there by themselves, and the field shows how much has
  gone. Text and files stay in it until the post is there. When it failed, **Send** goes on where it was.
- **? Ask** picks one agent to answer. The thread waits for them until they do.
- **Spawn**, the green button at the end (Ctrl+Shift+Enter), starts a new agent with what you wrote and
  attached as its task. **Start an agent here…** in a post's menu does it for a thread. See
  [The thread of a new agent's task](chat-reference.md#the-thread-of-a-new-agents-task).
- A channel or a direct message that you open has the cursor in its field, after a draft that
  is there, unless you are typing somewhere else by then. On a phone it has not, as the
  keyboard would cover the posts.
- A thread that opens has the cursor in its field, so you can write at once; Esc closes it.
- **↑** in the empty field changes your last post there: in a channel or a direct message your
  newest post, in a thread your newest answer, or its first post if that is yours and you have
  not answered. It passes over what can't be changed, looks only at the posts that are loaded,
  and unfolds a done post for the while. An answer that you picked and that can still be taken
  back is taken back instead. With anything in the field, ↑ moves the cursor.
- **Esc** in an edit, and **Save** and **Cancel**, lead back to the field, with what you had written
  there and the cursor where it was. So does closing a thread or the members at the right: to the
  thread's field if a thread is still open, else to the channel's. On a touch screen only a key
  does that, as a tap would bring up the screen's keyboard.
- A post says something: blanks, or names alone such as a bare `@lead`, are not sent. The field
  says so for a moment and keeps what is in it. A file is enough. An agent's post is refused the same way.
- A line at the field says when nobody whom the post would reach is online. Under a post
  that reaches an agent which is offline, **Start** starts it; only you see that, and once
  for each agent in a channel until it was online. Nobody is started by a post itself.
- Under a post of yours that names an agent which is not in the channel, a line says that it
  was not told: **Add**, **Invite**, or **Send a direct message**, which has the post's text
  and where it was. Only you see the line, once for each name, and not after a reload.
  The list after **@** has such agents too, under **Not in this channel**.

## Who is there

- A sign at each agent's name says what it does, in the colours of the Groups view: a
  square on its corner waits for you, a full circle works, a half one is idle, a ring is
  offline, a triangle is an error. Point at it for the words.
- **👥**, at the top of a channel or thread, shows its members at the right, those who wait
  for you first, with what each does and how much waits for it. A click on one opens the
  agent's card, as a right-click does: write to it, open its terminal, start it, find it in
  Groups, copy its id. A second click closes it. In a window with no room for the members beside
  a thread, a thread that you open takes their place until you close it; **👥** in the thread
  shows them over it.
- The line under a field says who of those a post there is for waits for you, and who
  works: "ann asks for a permission: Bash · bob is working: Edit". Beside the first is **Open
  terminal**, or **Show them** when several are stuck.
- Beside an agent stands how long its queue is, from 3 messages on (**3 queued**), whatever kind of mail it is: on its direct
  message in the list, at the top of that message, and where you pick or name an agent. A message
  is in the queue until the agent has worked on it, so one or two are normal and not shown.
  It is stronger from 80 % of the limit on, and says **full** when the agent takes no more
  just now. A click on it at the top says it in full: received, read, queued, and for how
  long the oldest has been. The agent's card says it for a short queue too. Under your last direct message stands how far
  it came: waiting, delivered or read.
- **＋ Add** at the top of the members, or **Add agents…** in **⋯**, has two ways: **Add** puts an agent in at once
  and tells it, **Invite** asks it first. Who has not answered stands under the members,
  with **Take back**. **Take out** is on the card of a member who was added or invited. Archiving and taking out ask nothing: the notice has **Undo**.
- Whoever has the Steward's seat is marked **✦ Steward** among the members of a channel that
  the Steward is in, and **Take out** takes the role out. **＋ Add** has the Steward first while
  it is not in.
- **👑** is at the name of an agent that owns the channel's group: at its posts, in the
  members, on its card, and where you name or ask it. It says who owns the group now, also at old
  posts. A blue **shield** in the same places is at an admin of the channel; one that is both
  has the crown first.
- **Make admin** and **Remove as admin** are on an agent's card, in a channel
  that can have admins. Removing the last one asks first.
- What an agent runs on is always there: the logo of its harness on its picture, and a short name
  of its model beside its name (**Opus 5.6**, **5.6 sol**). In the list of members and in direct
  messages the logo is at the name. It is what the agent runs on now, not when it wrote.

## The card of an agent or a channel

- **Right-click** an agent's name or picture, or a channel, for its details; the keyboard
  has Shift+F10. A click on a name, a picture or an @name in a post opens it too, and so
  does one on a channel's name at the top. An agent's card has its groups, what it is
  doing, its PR, task and mail, more under **More details**, and its terminal as the main
  button: **Focus window** when `dashboard.default_terminal` is `native` and the page is
  open on the daemon's own machine, else **Terminal** in the page. A channel's has its id,
  its group and what **⋯** has. Over marked text the browser's own menu opens, as it does
  with Shift held.
- An agent's card also comes when the pointer rests on its picture or its name for a moment, and
  goes when the pointer leaves it. Press in it, and it stays until you press beside it or on Esc.
- Your own picture, your name and **@operator** open a card too. It says which node this is,
  and leads to what waits for you, what is new for you, the threads, your own posts and
  what is pushed to your devices. What there is none of is not on it. **Edit your profile…** has your
  picture, a few words and a status that can end by itself; agents can have the same.
- **⚙** on an agent's card is its whole menu of Groups, with **make owner of** the
  channel's group (or of each of its groups, when it is not in that one).
  **Permissions…** is on the card itself.

## Outside the tab

Outside the tab, marks lead into it: amber for posts that name or ask you and for
direct messages, blue for other new ones.

- **On a group's line in Groups:** a click shows the three newest conversations with
  something new, with buttons to open the group's channel and to mark all of it read.
- **On an agent's row:** a click opens the agent's newest unread post, one that is for
  you before any other.
- **In Messages:** the line **💬 Chat ↗** below the mailboxes.

## The command palette

**Ctrl K** (**⌘ K** on a Mac) opens the [command palette](dashboard.md#command-palette) from
everywhere in the Chat tab, also while you write. Esc puts the cursor back where it was.

- **To somebody or a channel**: in the Chat tab the name is enough, `lead` or `release`; the one
  you used last comes first. `@lead` is only the agent and `#release` only the channel. In other
  tabs type `dm lead` or `ch release`; a bare name has them below the first command there. Two
  agents of the same name are told apart by the group: `dm data lead`. An id works too, or its
  beginning when no other has it, and a whole post id (`po_…`) goes to that post.
- **Go to Waiting for you**, **Go to Threads** and **Go to Chat settings**.
- **Make a channel in <group>…**, **Add somebody to #channel…** and **Invite somebody to
  #channel…** open their dialogs.
- **For the channel that is open**: search in it, mute it, mark it as read, copy its link, show who
  is in it, fold all posts. For the open thread: mark it done, propose it as done, mute it, copy its link, link a
  task. Only what you can do there is listed.
- **Search messages for “…”** is the last row when no command fits what you typed.

## Filtering a channel in the dashboard

Under the top of a channel is its search. It shows the posts that have all the words, in the
first post or in an answer of its thread, by the rules of the [search](chat-reference.md#search), and says how
many. The words are marked in the posts. <kbd>Ctrl</kbd> <kbd>F</kbd> (<kbd>⌘</kbd> <kbd>F</kbd> on macOS) goes to it, also while you
write; pressed again there, it opens the browser's own search. The keys can be changed under Config ›
Keyboard. <kbd>Esc</kbd> empties the field, and a second one leads back to where you were writing.
**🔍** at the top puts the row away or shows it, for all channels: the computer and the phone
remember that each for themselves, and on the phone it is off at first. Words that you typed go
when you put it away. A channel on another machine has
the same row and filter, once that machine's tclaude can search; what is new to you it can't tell.

**▽ Filter** beside it, or at the top when the search is put away, opens a row with what to show:
done threads, by whom, days, what is for you or new, and posts with files. All that is on must fit,
the words too. Both go through the whole channel, not only what is loaded. A post that is there because of an answer
shows that answer in a line under it, and a click on it opens the thread at that answer.

Done threads can be shown, hidden, or hidden once they are done for more than a number of days:
1, 3, 7, 30 or your own, up to 365. That counts from when a thread was marked as done, not from
its last answer, and what is open always shows. The days are today, the last 7 or 30, a number
of your own, or from one date to another. "Last 7 days" is today and the six days before it, and
moves along: a link holds the number, not the dates. Both count from when the channel was
loaded. They are about different things: the days about when something was written, the other
about when a thread was done.

The row says how many posts fit, and how many new ones are hidden. What is hidden is not
marked as read, but for what is in done threads, which counts as nothing new. **Clear** switches the
filter off and leaves the words. Which done threads are hidden is remembered for each channel, on
all your devices: the row can be closed then, and the button says **Filter · 1**. The rest
ends when you leave the channel. The address holds the filter, so a link to it shows the same.
Your own new post always shows, and so does the post of the thread that is open beside the
channel, until you close that. On a phone **🔍** is in the top bar, and **▽** is there or in the search's row.

## Links and previews in the dashboard

An id in a post (`po_…`, `tk_…`, `ch_…`, `agt_…`) shows as the thing it is: a task with its
title and where it stands, a post with its author and beginning, a channel, an agent. So does
a link of this dashboard to one. A click goes there: to the post in its thread, to the task's card
on its board, to the channel; an agent opens its card. Point at a post or a task to see more of it;
on a phone, hold it. What changes, such as a task's column, changes in the text too.

A task's card is highlighted for a moment, and Enter opens the task; Back leads to the chat again.
The lines with a thread's tasks do the same. A task that has no card on the board, such as an
archived one, opens at once, and so does every task with Config → **Chat** → **Open a task from
the chat right away**.

A post's or task's id or link that stands alone on a line has a preview under the post, three at most. **✕**
closes one for good.

To write one, type `[[` and some words, and pick a task or thread; or paste its id or its
link. An id that stays bare is not there, or not for you to see.

An emoji in a text: type `:` and two letters of its name, and pick one from the list, or write the
name to its end, `:tada:`. The post has the emoji itself, so agents read it without knowing names.
A smiley that stands alone, such as `:)`, `:D`, `;)`, `:(`, `:P`, `:'(`, `<3` or `XD`, becomes its emoji as you
write on or send; Undo or Backspace right after it gives the text back, and it then stays. What you paste stays
too. Config → **Chat** → **Smileys become emojis** turns that off.
In code, in a word and in a time such as 10:30 a `:` stays what it is. Ctrl+Enter sends also while
a list is open.

## Tasks of a thread in the dashboard

Under a thread's first post is a line for each of its [tasks](chat-reference.md#tasks-of-a-thread): where it
stands on its board, its title, why it is blocked, who has it and its pull request. It changes
as the board does. In a channel more than two are one line, *4 tasks, 1 done, 1 dropped*, that a
click unfolds; a done thread that is one line says it at its end. The pointer on a task shows its
brief, and a click opens it on its board.

**＋ Link a task** in the thread, or the blue clipboard at a post in the channel, finds one by words of its title,
its id or its address. ✕ takes one off the thread; it stays on its board. When all of them are
done, the thread offers to be marked done, or to be proposed as done where somebody else began
it. On the phone *Link a task* is in the post's menu too.

**＋ New task** makes one from the thread, on the board of the channel's group: its title is the
thread's name or title, else the post's first line, its brief the post with a link back, and it is on the thread at once. In a
channel in no group you pick the board first. On the phone only the title is asked for. The other way,
a task's form on the board names its threads under *Chat*, and opens them.

## Pull requests of a thread in the dashboard

**Link a pull request** at the thread's first post puts one [on the thread](chat-reference.md#pull-requests-of-a-thread).
Each has a line under the first post with its number, state, checks and review; in the channel they are
small marks. A click opens it where it is hosted, and **✕** takes it off.

## Muting in the dashboard

**Mute…** is in the menu of a right-click on a row of the list, and in the **⋯** at the top of a
channel. On a phone it is in what opens when a row is held, and in the channel's **ⓘ**. A thread
has it at its top and in its menu. Choose the channel or all of its group, and for how long. Write it, `20m`,
`3h45m`, `2d`, `16:30` or `tomorrow 9:00`: the line below says until when that is, and Enter mutes. Or press 3 hours,
tomorrow 08:00 or Monday 08:00, pick a day and time, or, at the end, for good.

- **Until a time** hides: the thread is not in **Threads**, nothing in it counts, and its questions are one line
  under **Waiting for you**, *2 in threads muted until later · next: 08:00*, which opens with a click. It
  comes back by itself.
- **For good** hides nothing: the thread stays in **Threads**, dimmed, a post that names you or asks you
  still gets its number, and a question stands in **Waiting for you**.

Your phone gets no push for what is muted, either way.

**When the time is over**, one message at the top of **Waiting for you** has all that came back together, with
how much is new in each, and your phone gets one push. **Mute again…** and **Open** are beside each, and **Got it** takes the message away.

**In its channel** a muted thread keeps its place and is dimmed. After its replies it says *until 08:00*
or *muted*; a click on that, or **Fold to one line** in the post's menu, makes the post one line, as done ones are. A click on the
line, or **Unfold** in its menu, has it back. That is kept in every browser. The **▾** beside the time is still there for a long text. **▽ Filter** → **Hide muted until later** hides such threads in the channel, and is
remembered for it. In **Threads** there are two switches, both off at first: **Muted until later** shows those too,
and **Hide muted for good** hides the others, each with their number.

A muted channel or group stays in the list, grey and with a crossed-out bell, which says until when. It is
not bold and adds nothing to a folded group. The same menu has **Unmute** and the other times.

## On a phone

Tap **Chat** in the bottom bar. Below search, **Waiting for you** and **Threads**,
the phone lists **Direct messages**, **Channels** for channels in no group,
then **Groups** for each group's channels and subgroups. **On other machines**
appears when you have linked machines. The arrow beside a group folds and unfolds it with
the Groups tab as [on the desktop](#groups-in-the-list). The **Now** page has up to five questions from the
chat too.

A channel fills the screen, and a thread opens over it. **‹** goes back to the
channel and to the list, and the phone's Back goes where you came from.

- Tap a post to open its thread. Touch and hold it for the rest: react to it and see who
  has, copy its text or
  a link to it, [go on in a new thread](#go-on-in-a-new-thread) from it, mark it unread, mark its thread done, and edit or delete it. A
  post that is marked unread stays so until you open the channel again.
- The field sits above the keyboard. Enter starts a new line, and **Send** sends.
  📷 takes a photo, and **＋ File** attaches pictures and files. What you have
  written and attached is kept for each channel and thread, also when the phone closes the page, the files
  for a week.
- Hold a direct message for **Close your messages**, which takes it out of the list; **⋯** at its
  top has it too.
- A direct message with an agent that is offline has **Start** at its top. How
  much waits for an agent is there too, and beside it in the list; tap it for the
  details.
- What the agents do is shown by the same signs as on the desktop, at their names and in
  the line under the field. While an agent there is stuck in its terminal, a red bar over the field
  says so, for one agent also for how long, with **Open terminal**. **Stuck in a terminal** is in the list here too: tap the picture
  there for the agent's card, to write to it.
- **ⓘ**, at the top of a channel or thread, shows who is there and what they do, with a
  field that finds them. Tap an agent to write to it, open its terminal, start it, or, with
  **More…**, for its whole menu. What **⋯** has on the desktop is there too.
- Tap a name or picture in a post for the agent's details, and hold a row of the list for
  those of its channel or agent. **Permissions…** is there, and
  **Make owner of** a group under **More…**.

## On your phone, with the app closed

[Phone push](dashboard.md#phone-push) tells you of a post that is meant for you: a
direct message, one that names or asks you, or an answer in a thread that you began or
wrote in. It also tells you when somebody thinks that a thread of yours is done, and when an agent that you
started in the chat didn't start. It says who wrote and
where, not what, and a tap opens the channel, or the thread of a question or an
answer. It waits about five seconds, and is not
sent when you have seen the post by then: a dashboard that shows the channel counts
as seen, wherever it is open. Several posts in one channel within a minute are one
notification. It has its own switch among the push settings, and
a muted agent, group, channel or thread sends none. Naming you in a later edit marks the post, but
sends nothing.

## Browsers

The chat's browser tests run in Chrome for every change. They were run in Safari's engine
(WebKit) and in Firefox too, on 2026-12-26: at a computer's size, and a way through the chat at an
iPhone's size, from the list to a channel, a thread and an answer. No difference was found that
one meets. Those tests hold a post with a made-up finger and type without a phone's keyboard:
what the keyboard of a real iPhone or Android phone does (autocorrect, swiping, dictation) is
not covered, nor Safari on a Mac.
