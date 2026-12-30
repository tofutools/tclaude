# Answer from your phone

An agent asks, and you're on the sofa. The dashboard opens on your phone too, with a layout of its own. At first it can
only be opened on the machine where tclaude runs, so you let your phone in once.

## Let your phone in

Your phone gets a door of its own, beside the dashboard you know. It opens only for a device with your **key file**, and
then asks for your **passphrase**. Without the file, nobody gets as far as that question. Whoever has both can do all that
you can: approve requests, type into terminals, change the settings. So your phone needs a screen lock.

In the dashboard:

1. Open **Config › Daemon & network**. The setup is at the bottom of the page.
2. Under **Bind**, write `0.0.0.0:8443`. That means: in every network that your machine is in.
3. Think up a passphrase and a password for the key file, and click **Generate material**.
4. Download both files: the key for your phone (**Download .p12**) and your machine's certificate (**Download CA cert**).
5. Restart agentd: **Config › Installation › Restart**. Your agents go on working.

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

The address is `https://`, one of the addresses that Config shows, and `:8443`, for example `https://192.168.1.20:8443`.
Choose the key when the phone asks, and enter your passphrase. It asks again after 30 days.

!!! warning "Does the browser warn you about the certificate?"
    Don't go on. Step 2 is missing on the phone, or something else answers in place of your machine and would
    get your passphrase.

### Good to know

- **You lost the phone?** Make everything new: tick **regenerate** in the same setup, or run
  `tclaude remote-access setup --regenerate-certs`, and restart agentd. From then on no old key gets in, so each of your
  devices needs a new one. A single device can't be shut out.
- **The key file stays on your machine too,** and the dashboard offers it for download. Once it's on the phone, you can
  delete it: `~/.tclaude/data/remote-access/clients/phone.p12`.
- **Only at home, or from anywhere?** At home it works in your own network. For the road, use a VPN that both
  devices are in, and add your machine's name there under **Add host name(s)**. Don't open a port in your router for it.
- **A second device** gets a key of its own: **Add device** in the same place.

Who gets in, and that a lost key no longer does, was tried on Linux. The steps on the phone come from what Apple and
Google describe. They weren't tried on a real phone, and the names in its settings can differ.

## Look something up

- [On a phone](dashboard.md#on-a-phone): every view of the phone's layout, its terminals and notifications
- [Operating remotely](remote.md): every setting, and other ways in
