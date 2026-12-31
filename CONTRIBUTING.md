# Contributing to KnurlOS

Thank you for wanting to help. KnurlOS is at its beginning. What helps most now is an [issue](../../issues) about what you want from a home server, or what annoys you in the one you have.

## Changing the code

- Open an issue before a large change, so nobody works for nothing.
- Every change goes through a pull request and comes with a test.
- Keep it light. A new library or a new process that always runs needs a good reason.
- All words that a person reads are in `words/en.json`.

You need Go, `make` and `shellcheck`, on Linux or a Mac.

| Command | What it does | It also needs |
|---|---|---|
| `make check` | Format, tests, licenses of the libraries | |
| `make screens` | Uses the screens in a real browser | Chrome |
| `make vm` | Installs the package on Debian 13, cuts the power, takes a disk out, and compares what the panel says with what the server says | QEMU |
| `make weight` | Measures memory, processor and disk for 10 minutes | QEMU |
| `make deb ARCH=amd64` | Makes the Debian package in `build/` | |

GitHub runs the first four for each pull request.

## The license of your work

KnurlOS uses the [PolyForm Shield License 1.0.0](LICENSE). When you send a contribution, you agree that:

- you keep the copyright of your work,
- your work is licensed under the same license,
- you have the right to send it, and
- I, Tarik Caramanico, may also license your work under other terms as part of KnurlOS. For example, this lets me move KnurlOS to an open source license later.

## Code from other projects

Only add code or libraries under a license like MIT, BSD, ISC or Apache 2.0, and keep their notices. No code under the GPL, LGPL or AGPL goes into KnurlOS. Tools under the GPL, like Btrfs and Samba, are fine as separate programs that KnurlOS starts.
