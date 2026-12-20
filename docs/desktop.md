# Desktop pages

`ada serve` can show Ada's records in a browser on your computer. It is off by
default. Turn it on in your settings file, then start Ada:

```json
{"desktop": {"enabled": true}}
```

1. Run `ada serve`. It prints the address it listens on.
2. Run `ada desktop` and open the link it prints.

The link signs in one browser, once. The sign-in lasts 12 hours or until
`ada serve` stops. Run `ada desktop` again for another browser.

## What you can do

- **People:** paired chat accounts, and who is waiting with a pairing code. The
  codes are not shown: ask the person for theirs and type it here. You can also
  remove a paired account. One listed in a channel's `allow` setting is paired
  again when `ada serve` next starts.
- **Jobs:** scheduled jobs and their last 50 runs. Turn a job on or off, or
  remove it. Add jobs with `ada schedule add`.
- **Facts:** what Ada remembers about the owner. Add one, or have Ada forget one.
- **Proposals:** learning proposals waiting for a decision. Keep or reject them.
  To keep project knowledge, use `ada learn keep` with its version.
- **Approvals:** the last 50 decisions, to read only.

Changes follow the same rules as the [pairing](channels.md), [schedule](schedule.md),
[profile](memory.md) and [learning](learning.md) commands. Each one is noted in
the output of `ada serve`. When Ada cannot finish a change because of a fault,
the page says so and the error is in that output.

## Who can open it

Anyone who can read your data directory can get a sign-in link. They can
already read the records there, but a sign-in also lets them change records and
let a new chat account talk to Ada as you, which lasts until you remove it. Keep
the directory readable by you alone. Without signing in, every request to read
or change a record is refused.

| Setting | Default | Meaning |
|---|---|---|
| `desktop.enabled` | `false` | Serve the pages from `ada serve`. |
| `desktop.listen` | `127.0.0.1:8095` | IP address and port. |
| `desktop.allow_network` | `false` | Required for any address that is not loopback. |

By default only programs on this computer can connect. Ada also refuses
requests to read or change records that come from another web site or another local port, and
requests that name the computer by anything but an IP address or `localhost`.
The browser keeps the sign-in for this one address, so no other site receives it.

The connection is plain HTTP. With `allow_network`, anyone on the network path
can read the pages, take over a sign-in and change records as you, so use it
only on a network you trust. `ada serve` says when the pages are open to the network. With
`"listen": "0.0.0.0:8095"` the link from `ada desktop` names `127.0.0.1`.
Replace that with this computer's address to open it on another device.

While Ada serves, `<data_dir>/desktop.json` holds the next sign-in code, and
she removes the file when she stops. On Unix its mode is 0600. Windows inherits
directory access controls.
