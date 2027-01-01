# The mockup

The screens of KnurlOS, drawn as one page that you can use. [Try it in your browser](https://tarikbc.github.io/KnurlOS/). It is the reference for the look, the words and the motion of the real panel.

There is no server behind it. The names, files and numbers are examples, and nothing that you type or upload leaves your browser.

## The bar at the top

It is not part of KnurlOS. It changes what you see:

- **Situation:** normal, after a restart, a disk fault, no connection, the first setup, the sign-in.
- **Disks:** one, two or four.
- **Phone or Computer,** and **Light or Dark.**

You can also put these in the address: `?state=locked&disks=4&view=phone&theme=dark`. The situations are `normal`, `locked`, `disk`, `offline`, `setup` and `signin`. A screen is `tab=files`, `apps`, `hermes` or `server`, and `sub=disks`, `network` or `people` for the pages inside Server.

## Try the phone screens

I use sample data for these steps. The mockup never requests a real token or a passkey.

- Select **Sign in** and try **Sign in with this device**.
- In **Server → Network**, select **nas.example.net**. Continue to the Cloudflare example and the phone instructions.
- In **Server → People → Alex**, open **Passkeys**. Remove the example iPhone and add it again.

## Change it

Plain JavaScript and CSS in [`src/`](src), no framework. You need only Python 3:

```sh
python3 mockup/build.py
```

Then open `build/mockup/index.html`.

## Work of others

- The typeface is [Barlow](https://github.com/jpt/barlow), under the [SIL Open Font License](src/fonts/OFL.txt).
- The Hermes picture is from [Hermes Agent](https://github.com/NousResearch/hermes-agent) by Nous Research, under the [MIT License](src/hermes/LICENSE).
- Most app logos come from [Simple Icons](https://simpleicons.org) (CC0). Logos and names belong to their owners. They are here only to name each app, and I remove one if its owner asks.
