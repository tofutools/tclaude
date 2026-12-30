# Answer from your phone

An agent asks, and you're on the sofa. The dashboard opens on your phone too, with a layout of its own. At first it can
only be opened on the machine where tclaude runs, so you let your phone in once.

## Let your phone in

Your phone gets a door of its own, beside the dashboard you know. It opens only for a device with your **key file**, and
then asks for your **passphrase**. Without the file, nobody gets as far as that question. Whoever has both can do all
that you can: approve requests, type into terminals, change the settings. So your phone needs a screen lock.

In the dashboard:

1. Open **Config › Daemon & network**. The setup is at the bottom of the page.
2. Under **Bind**, write `0.0.0.0:8443`. That means: in every network that your machine is in.
3. Think up a passphrase of at least 8 characters, and a password for the key file. Click **Generate material**.
4. Download both files: the key for your phone (**Download .p12**) and your machine's certificate (**Download CA cert**).
5. Restart agentd: **Config › Installation**, under **Start automatically**. Your agents go on working.

![The first-time setup in Config: an address, a passphrase, and a password for the phone's key file](assets/phone-open.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude remote-access setup       # asks for both, and says where the files are
tclaude remote-access status
```

Then restart agentd.

</details>

### On the phone

Bring both files to the phone in a way you trust, for example by cable. Keep the key file's password out of the same
message. Then:

| | iPhone (iOS 16.4 or newer) | Android |
|---|---|---|
| **1. The key** (`phone.p12`) | Open the file, then install the profile in **Settings** | **Settings**, search for *certificate*, install it as **VPN & app user certificate** |
| **2. Your machine's certificate** | Install it the same way, then switch it on in **Settings › General › About › Certificate Trust Settings** | In the same place, install it as **CA certificate** |
| **3. Open the dashboard** | In Safari | In Chrome |

!!! note "What step 2 means"
    From then on your phone believes your machine about **any** website, not only about the dashboard. So do it only
    with a machine that is yours, and take the certificate off the phone when you no longer use this.

    The key behind it stays on your machine, for ten years. Agents in tclaude's sandbox can't read it. An agent
    [without a sandbox](sandbox-guide.md#what-may-this-agent-reach) can.

The address is `https://`, your machine's address in your network, and `:8443`, for example
`https://192.168.1.20:8443`. Choose the key when the phone asks, and enter your passphrase. From then on the phone
alone is enough, for 30 days.

!!! warning "Does the browser warn you about the certificate?"
    Don't go on, and don't enter your passphrase. Either step 2 is missing on the phone, or your machine has a new
    address: add it in Config under **Add host name(s)**, and restart agentd. If it's neither, something else answers in
    place of your machine.

### You lost the phone

A single device can't be shut out, so make everything new:

1. Fill in the same setup again, with a new passphrase, and tick **regenerate**. Or run
   `tclaude remote-access setup --regenerate-certs`.
2. Restart agentd. From now on no old key and no old login gets in.
3. Did the phone get push messages? They don't come through this door. Remove it under **🔔 › Phone push… › Devices**.
4. Set up your other devices again, with both new files, and take the old certificate off them. Names you added have
   to be added again too.

### Good to know

- **From the road,** use a VPN that both devices are in. Add your machine's name there under **Add host name(s)**, and
  restart agentd. Don't open a port in your router for it.
- **A rented server** often has a public address, and `0.0.0.0` includes that one. Nobody gets in without a key, but
  it's better to write the server's VPN address there.
- **The key file stays on your machine too,** and the dashboard offers it for download. Once it's on the phone, delete
  it in `~/.tclaude/data/remote-access/clients/`, and the copy among your downloads.
- **A second device** gets a key of its own: **Add device** in the same place. A key is good for two years.
- **No answer at all?** The phone is in another network, or a firewall on your machine blocks port 8443.

Who gets in, and that a lost key no longer does, was tried on Linux. The steps on the phone come from what Apple and
Google describe. They weren't tried on a real phone, and the names in its settings can differ.

## Answer a question

What waits for you comes first, whichever team it's from. Three things wait here: two questions, and a request to allow
something.

1. Open the dashboard. In **Now**, tap a question under **Needs you**.
2. Tap one of its answers, or write your own and tap **Send**. The phone's own Back leads to **Now** again.
3. A request for access has its buttons right there: **Approve** or **Deny**.

![Now on a phone: ada asks for something it may not do, and two questions wait](assets/phone-answer.png)

- **Changed your mind?** After a tap on an answer, **Undo** stands there for a few seconds. Later, just write to the
  agent in the same thread.
- **Approve** holds for this one time. If the card says *asks for 15 min of sudo*, it holds for that long. Tap the
  card's text for the whole request.
- **The time on the card** is how long you have. When it's up, the answer is no. If there's a **+5 min** button, it
  gives you more.
- **‹ at the top** goes to the channel instead, and once more to all channels.
- **An agent that asks in its terminal** has **Open** on its card: see [the next section](#look-at-an-agents-terminal).

The number on **Now** at the bottom says how much waits for you.

## Look at an agent's terminal

See what an agent does right now, answer what it asks there, and tell it something.

1. In **Now**, tap **Open** on the card of an agent that asks, or tap any agent in the list.
2. Read. The keys below the terminal answer it: **1**, **2** and **3** choose. If the choices have no numbers, use
   **↑**, **↓** and **⏎**.
3. Tap **Message …** to write to the agent, then **Send**.

![An agent's terminal on a phone: it asks whether it may run its tests, with the keys to answer below](assets/phone-terminal.png)

- **To stop what the agent is doing,** tap **Esc**, or **^C** in Copilot. Tap **^C** only once: a second tap can end
  the agent.
- **Too small?** Pinch to make the text larger. Each terminal remembers its size.
- **What came before:** swipe down with one finger.
- **To copy something,** touch and hold the text.
- **⌨** is for typing into the terminal itself. For telling an agent something, **Message …** is the better way: there
  you can read it through before it goes, and add a picture.

More: [Terminals on a phone](dashboard.md#terminals-on-a-phone).

## Let it tell you

Your phone can tell you when an agent needs you, also while it's locked and tclaude is closed. **On an iPhone,** first
add tclaude to the Home Screen (**Share › Add to Home Screen**) and open it from there.

1. Tap **More › Phone push**. If it says that notifications are off, tap **Turn on**.
2. Switch on **This device**, and allow notifications when your phone asks.
3. Tap **Send test**, and lock your phone to see it arrive.
4. Tick what else you want to hear about, such as **an agent goes idle**.

![Phone push on a phone: a switch for this device, and a list of what to be told about](assets/phone-push.png)

**What anyone can read on your locked phone** is who needs you, and for what kind of thing:

| What happens | What the phone shows |
|---|---|
| dora asks you in the chat | **tclaude: dora asks you** · # search |
| ada asks for a right | **tclaude: access request** · ada asks for groups.create |
| dora asks in its terminal | **Claude: Awaiting permission** · dora |
| ben has a question on a task | **tclaude:** and the question's title · ben · webshop |

An agent whose name is more than one word is called by its folder. A message or a question shows its group's name too, and
its title as the agent wrote it. What a chat post says isn't in it, nor an agent's reason for a request.
To show even less, tick **Content-free**: then it only says **tclaude needs you**.

**Whose service it goes through:** on an iPhone, Apple's. On Android, Google's, or Mozilla's if you use Firefox. The message
is encrypted, so they can't read it. They do see that tclaude on your computer sent one, when, and to which device.

**To open what it tells you about,** the phone has to reach your computer, as in [Let your phone in](#let-your-phone-in).
The message itself arrives anywhere. If your phone is offline for more than 10 minutes, it's dropped. **Now** still shows
what is still waiting; a request for a right may have run out by then.

We haven't tried these steps on a real phone yet. If they don't work on yours, please
[tell us](https://github.com/tofutools/tclaude/issues).

More: [every kind of message, and the commands](notifications.md#push-to-your-phone-web-push).

## Look something up

- [On a phone](dashboard.md#on-a-phone): every view of the phone's layout, its terminals and notifications
- [Operating remotely](remote.md): every setting, and other ways in
