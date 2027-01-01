<p align="center">
  <img src="res/readme/lockup.webp" width="400" alt="KnurlOS: a black knurled thumbscrew and the name on a metal plate">
</p>

<h3 align="center">A home server that stays yours: Debian, with one good panel for your phone and your computer.</h3>

<p align="center">
  <b>I am building it now. There is nothing to install yet.</b><br>
  But the screens are drawn, and you can use them in your browser.<br>
  Your files, your apps, your disks and your backups, on a small computer in your home.
</p>

<p align="center">
  <a href="https://tarikbc.github.io/KnurlOS/"><img src="https://img.shields.io/badge/Try_the_mockup-in_your_browser-1f7a3a?style=for-the-badge" height="34" alt="Try the mockup in your browser"></a>&nbsp;
  <a href="#where-it-is-now"><img src="https://img.shields.io/badge/Status-Being_built-3a3e42?style=for-the-badge" height="34" alt="Status: being built"></a>&nbsp;
  <a href="https://github.com/tarikbc/KnurlOS/issues"><img src="https://img.shields.io/badge/Ideas-Tell_me-3a3e42?style=for-the-badge" height="34" alt="Tell me your ideas in an issue"></a>
</p>

<p align="center">
  <a href="#why-knurlos">Why KnurlOS</a> &nbsp;·&nbsp; <a href="#try-the-mockup">Try it</a> &nbsp;·&nbsp; <a href="#screens">Screens</a> &nbsp;·&nbsp;
  <a href="#what-it-will-do">What it will do</a> &nbsp;·&nbsp; <a href="#where-it-is-now">Where it is now</a> &nbsp;·&nbsp; <a href="CONTRIBUTING.md">Help</a>
</p>

<p align="center">
  <a href="https://tarikbc.github.io/KnurlOS/"><img src="res/readme/hero.webp" width="860" alt="The KnurlOS mockup. On a computer: Everything is working, a metal plate with a gauge for each of the two disks, the apps, and the backups of today. On a phone in front of it: a folder of photos"></a>
</p>

## Why KnurlOS

The easy systems for home servers take the server away from you. They write over the settings you change, keep parts closed, or put them behind a paid edition. The open ones leave your server alone, but they expect an administrator. I want both: easy, and still my own Debian.

- **It is my server.** I review disk changes before I approve them. I can still open the disks after I remove the panel.
- **It tells the truth.** Every number has a time, and "Everything is working" is never old news. If the panel does not know, it says so.
- **Encrypted storage.** I use a disk passphrase and keep a recovery key on paper. Keeping an existing volume preserves its original encryption settings.
- **One disk or many.** Before you choose, you see what happens to your files when a disk stops.
- **For the family too.** They get the photos, the films and their folder, and never have to see the word "server".
- **It stays out of the way.** An easy home system that I measured kept 3 GB of memory and most of a processor core for itself. The limit for KnurlOS is 60 MB and 1%.

## Try the mockup

[**tarikbc.github.io/KnurlOS**](https://tarikbc.github.io/KnurlOS/) is every screen in one page, on your phone or your computer. No server is behind it: the data is an example, and nothing that you type or upload leaves your browser. The bar at the top changes the situation, the number of disks and the theme.

| Open | Try this |
|---|---|
| **[First setup](https://tarikbc.github.io/KnurlOS/?state=setup&disks=4)** | Choose "Start with empty disks", then tap a disk to stop it and see which files stay |
| **[The power failed](https://tarikbc.github.io/KnurlOS/?state=locked)** | Type any passphrase and watch the disks open. Type "wrong" to see it fail |
| **[A disk stopped](https://tarikbc.github.io/KnurlOS/?state=disk)** | Tap "Show me how", and the picture changes the disk before you do |
| **[Sign in](https://tarikbc.github.io/KnurlOS/?state=signin)** | Try “Sign in with this device” with an example passkey |
| **[Safe address](https://tarikbc.github.io/KnurlOS/?tab=server&sub=network)** | Select the example name. Follow the steps without a token |
| **[Files](https://tarikbc.github.io/KnurlOS/?tab=files)** | Drag, rename, delete and undo. On a computer, press Space to look at a photo |
| **[Apps](https://tarikbc.github.io/KnurlOS/?tab=apps)** | Update Immich, and see which app uses the memory |
| **[Hermes](https://tarikbc.github.io/KnurlOS/?tab=hermes)** | Ask it to restart Immich. It has to wait for your slide |

## Screens

<div align="center">

<table>
<tr><td align="center"><img src="res/readme/files.webp" width="400" alt="Files on a computer: the places at the left, a folder of films in the middle, and one film at the right with its player, its actions and its older versions"><br><sub>Your files, with older versions and an undo</sub></td><td align="center"><img src="res/readme/disks.webp" width="400" alt="Disks: a server with four disks, and a picture of six files on them. Disk 2 is stopped in the picture, and it says: All files are still here"><br><sub>Stop a disk in the picture, before one stops in the server</sub></td></tr>
<tr><td align="center"><img src="res/readme/apps.webp" width="400" alt="Apps: a bar shows how much memory each app uses. Immich is open at the right, with its update, its state and the last lines of its log"><br><sub>Your apps, and what each one costs</sub></td><td align="center"><img src="res/readme/hermes.webp" width="400" alt="Hermes: it read the state and the log of Immich, and asks to restart it. A slide waits for the answer. The jobs are at the right"><br><sub>Hermes asks, and you decide</sub></td></tr>
</table>

<table>
<tr><td align="center"><img src="res/readme/setup.webp" width="190" alt="First setup on a phone: keep the files or start with empty disks, then two copies, three copies or one copy, each with the space it gives"><br><sub>The first setup</sub></td><td align="center"><img src="res/readme/locked.webp" width="190" alt="The disks are locked: the power failed at 11:20 and the server started again. A field for the disk passphrase"><br><sub>Unlock after a power cut</sub></td><td align="center"><img src="res/readme/disk.webp" width="190" alt="One disk stopped: your files are safe on disk 1. A list of what has no copy in the cloud, and a key: Show me how"><br><sub>A disk stopped</sub></td><td align="center"><img src="res/readme/net.webp" width="190" alt="Network: at home, Meshnet and Tailscale with a light for each, the safe address, and the devices that can enter"><br><sub>Who can reach the server</sub></td></tr>
</table>

<img src="res/readme/theme.webp" width="600" alt="The Home screen, half in light and half in dark"><br>
<sub>Light and dark</sub>

</div>

## What it will do

This is version 1, as I have designed it.

- **Install with one command** on a clean Debian 13, then finish on your phone. The setup asks one question on each screen, and erases nothing before the last one.
- **Keep the files you have.** Coming from another system, the disks open read-only first. Your files stay where they are.
- **Encrypted disks** that open with one passphrase, and a recovery key for your paper. The server tests every month that the key still works.
- **Two copies, three copies or one,** on disks of different sizes. Add a disk, change a small one for a larger one, or change the layout later.
- **When a disk stops,** you see which one it is, its serial number, what is safe, what has no other copy, and how to change it.
- **Your files in the browser:** photos, films and music play there, uploads go on where they stopped, and you find a file by its name as you type.
- **Older versions and a trash:** every hour for a day, every day for a month, every month for half a year.
- **Shared folders** for Mac, Windows and Linux, with Time Machine.
- **Apps as normal Compose files.** Before you add one, you see its memory and the folders it can open. If an update does not start, the old version comes back by itself.
- **Virtual machines:** see them, start them, stop them and copy them.
- **From anywhere, without an open port:** Meshnet or Tailscale, connected and managed in the panel.
- **A safe address** with a real certificate, for Face ID and alerts, the same at home and away.
- **Cloud backup** that is encrypted before it leaves, to Backblaze B2, S3 or another computer. It shows the price for a month, what is not in it, and a test that gets three files back.
- **Alerts only when you must do something,** and one from outside when the server is silent, because a server without power cannot call you.
- **People:** each one with their own folders and apps.
- **Hermes, if you want it.** [Hermes Agent](https://github.com/NousResearch/hermes-agent) can look, find and suggest. The panel holds the limits: it asks before it changes something, and it can never erase a disk or see your passphrase.
- **Remove it** with `apt remove knurlos`. I keep [the manual opening procedure](OPEN.md#manual-read-only-access) off the server.

## Light by design

The rule: nothing works when nobody asks. These limits are tests, so a change that breaks one does not go in.

| When nothing happens | Limit |
|---|---|
| Memory | less than 60 MB |
| Processor | less than 1% of one core |
| Disks | KnurlOS never wakes them |
| Home, in your network | open in less than a second |

While somebody has the panel open, the limits are 100 MB and 3%.

Only two small programs always run. The one that needs root starts when it is needed, has a fixed list of actions, and ends. There is no database server and no search service: on the Intel N150 in my server, looking through 500,000 file names takes 15 ms.

## What it will run on

Debian 13 on a 64-bit PC with 2 GB of memory or more, and a disk for your files. It does not matter who made the computer: every server gets the same panel, with one gauge for each disk. It shows the apps in Docker and the timers of systemd, not Podman or cron.

## Where it is now

The design is done, and I am writing the code now, in this order. Each part ends with something that a person can use.

I took these pictures in the panel with data from an example server.

<div align="center">

<table>
<tr><td align="center"><img src="res/readme/now-home.webp" width="190" alt="Home on a phone: Everything is working, checked now. Two gauges show the disks, with their temperature. Below them are the apps"><br><sub>Home, with the time of the last look</sub></td><td align="center"><img src="res/readme/now-disk.webp" width="190" alt="Disk 2 is not here: your files are safe on the other disks. Its label says 9PX4"><br><sub>Which disk it is, by its label</sub></td><td align="center"><img src="res/readme/now-app.webp" width="190" alt="An app that does not start: it tried 14 times. Its last lines say that the database is not there"><br><sub>Why an app does not start</sub></td><td align="center"><img src="res/readme/now-jobs.webp" width="190" alt="Jobs: the cloud backup did not work, a timer does not run, a copy is late, and the others worked"><br><sub>The jobs that you made, also a late one</sub></td></tr>
</table>

</div>

### From a browser to the Home Screen

During setup, choose a **username** without spaces, such as `alex.lee`. KnurlOS saves new usernames in lowercase. If you already have an account, your original name still works.

I use one address for the panel and its passkeys. Each server owner chooses a name under their own domain.

1. In **Server → Safe address**, enter a name such as `nas.example.net`. The name and its private IP address appear in public DNS.
2. In Cloudflare, give the token **DNS Edit** and **Zone Read** for that zone only. The token can change all DNS records in that zone.
3. Enter the token and your panel password in the panel. Review any existing records before you approve their replacement. KnurlOS sets the main name and its `home.` name. It uses temporary TXT records for the certificate.
4. Open the safe address and sign in again. In **Server → You**, select **Put the panel on your phone**. Scan the code on a computer or follow the steps on your phone.
5. Open the app from the Home Screen. Select **Add this device** and confirm your panel password. Your device can now ask for Face ID, a fingerprint or its own code.

A certificate does not give you a route home. Away from home, the phone still needs a working private network. If the connection fails, the panel shows the last disk readings in gray with their age. Signing out clears them.

To remove a passkey, open **Server → You** and select the device. Existing sessions stay open. Resetting the password with a server code removes all passkeys and ends the old sessions. To remove the DNS records, use **Stop using this address** before you revoke the Cloudflare token.

<div align="center">
<table>
<tr><td align="center"><img src="res/readme/now-address-ready.webp" width="190" alt="The main and home addresses and the certificate renewal date"><br><sub>The safe address</sub></td><td align="center"><img src="res/readme/now-phone-add.webp" width="190" alt="A password check before the device creates a passkey"><br><sub>Add a passkey</sub></td><td align="center"><img src="res/readme/now-phone-face.webp" width="190" alt="Device sign-in with a password option"><br><sub>Sign in on this device</sub></td><td align="center"><img src="res/readme/now-home-lost.webp" width="190" alt="The last disk readings in gray after a connection loss"><br><sub>When the connection stops</sub></td></tr>
</table>
</div>

### After a restart

I can open an existing set of registered LUKS2 disks from my phone. The system disk, KnurlOS and my private network start first. The panel shows which disks it found and what must wait. My disk passphrase stays separate from the account password.

I check the mount before I start the services that need it. If a member of a known mirror is absent, I ask before opening the remaining copy for reading. I keep the data services off during recovery.

<div align="center">
<table>
<tr><td align="center"><img src="res/readme/open-locked.webp" width="190" alt="Two registered disks wait for their disk passphrase"><br><sub>After a restart</sub></td><td align="center"><img src="res/readme/open-missing.webp" width="190" alt="The second disk is missing. Its label and options for recovery appear."><br><sub>A missing disk</sub></td><td align="center"><img src="res/readme/open-opening.webp" width="190" alt="The first disk is open. The second is opening. Services wait."><br><sub>Progress from the server</sub></td><td align="center"><img src="res/readme/open-alerts.webp" width="190" alt="Settings for phone alerts, email and the outside signal"><br><sub>Where to send a warning</sub></td></tr>
</table>
</div>

**Server → Alerts** lets me confirm test delivery on a phone or by email. I can also send an empty signal to an independent service each minute. The outside service can warn me if five minutes pass without a signal.

My [startup guide](OPEN.md) explains how I register existing disks, connect service units and test alerts.

### Disks and setup

I use **Server → Disks → Disk setup** to review existing folders or compare encrypted layouts.
I can stop a sample disk to see how many copies remain.
A new layout erases the selected disks.
I check a separate backup and each disk label before I confirm.

My [storage guide](STORAGE.md) covers folder access, replacement, recovery keys and interrupted operations.
I test disk changes in disposable Debian guests.

### Progress

| | Part | Done when | |
|---|---|---|---|
| 0 | **Base** | It installs on a clean Debian and shows the sign-in | Done |
| 1 | **See** | The panel shows a real server for a week and is never wrong | Week on a real server pending |
| 2 | **Unlock** | After a power cut, I open the disks from my phone, away from home | I can open registered disks |
| 3 | **Disks and setup** | Every test with a pulled disk, a power cut and a full disk passes | I am here |
| 4 | **Files** | My family uses only the panel for a week | |
| 5 | **Apps, machines and network** | Ten apps update and go back without SSH | |
| 6 | **Backup and Hermes** | A full folder comes back from the cloud | |
| 7 | **For everybody** | A stranger installs it without a question | |

What helps me most now is [an issue](https://github.com/tarikbc/KnurlOS/issues): what you want from a home server, what annoys you in the one you have, or what is not clear in the mockup. [CONTRIBUTING.md](CONTRIBUTING.md) has the rest, and [`mockup/`](mockup/) has the source of the screens.

## The name

<img align="right" src="res/readme/screw.webp" width="130" alt="A black knurled thumbscrew on a metal plate">

A **knurl** is the pattern of small ridges on a metal knob, so your fingers can turn it. The disks in my server are held by black screws with a knurl, and I open them without a tool. That is what I want from the whole system: you can open it with your own hands.

The screws are in the panel too. They show how full a disk is, and they are the knob on every slide and switch.

## Credits

KnurlOS will stand on other people's work: **[Debian](https://www.debian.org)**, **[Btrfs](https://btrfs.readthedocs.io)** and **[cryptsetup](https://gitlab.com/cryptsetup/cryptsetup)** for the disks, **[Samba](https://www.samba.org)** for the shared folders, **[Docker](https://www.docker.com)** for the apps, **[libvirt](https://libvirt.org)** for the machines, **[restic](https://restic.net)** for the backup, and **[Cockpit](https://cockpit-project.org)** for the rare tasks. It is based on Debian, and the Debian project is not part of it.

The typeface is **[Barlow](https://github.com/jpt/barlow)** by Jeremy Tribby. Most app logos in the mockup come from **[Simple Icons](https://simpleicons.org)**. Logos and names belong to their owners and are here only to name each app.

## License

The source of KnurlOS is public, under the [PolyForm Shield License 1.0.0](LICENSE). You can use it at home or at work, read it, change it and share it. You cannot sell it or publish a product that competes with it, not even for free. This is not an open source license.

If I ever stop KnurlOS, the license lets others continue it. A home server should not depend on one person.
