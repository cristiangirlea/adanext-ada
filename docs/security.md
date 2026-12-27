# Security

What stands between Ada and your computer, and what does not. The operating system is the real
boundary; the rest is checks that stop plausible accidents.

## The boundaries

- **Who can talk to Ada, and what Ada may start.** Pairing and allowlists decide who reaches
  Ada ([Channels](channels.md)); approvals decide which writes and sends it may start
  ([Approvals](approvals.md)). Neither limits what a started program can then do.
- **Commands.** A script job's command runs only through the adanext-exec gate: a policy
  allows or refuses it, a timeout stops its whole process tree, and an audit line records it.
  No setting, and no isolation mode, starts a script without the gate.
- **Environment.** A program Ada starts gets an allowlist of variables, never Ada's whole
  environment, so a key or token kept under a name of its own reaches only the program named
  for it.
- **Isolation.** It is off by default: a script then runs as you. With `isolation.mode`
  `container` or `user`, a script job runs where it cannot read your home or Ada's data,
  read-only unless you turn `write` on. In a container it reaches only the hosts its job
  lists; as an account, only as far as the firewall rules you set up hold it.
- **Work that cannot be isolated yet is not run outside.** While isolation is on, a
  delegation from a chat channel, the desktop pages or a schedule is refused and the knowledge review of
  `ada serve` is skipped, since both start hrn on this computer.
- **Ada itself runs as you, in every mode.** Its own tools (reading files under the
  configured roots, fetching a public page, MCP tools, memory) and its connections to model
  providers and HTTP MCP servers are held by their own checks and by approvals, not by the
  operating system.

[What it does not cover yet](#what-it-does-not-cover-yet) lists where each of these ends.

## Commands

Every command a script job runs goes through
[adanext-exec](https://github.com/cristiangirlea/adanext-exec): Ada starts
`adanext-exec run --agent ada --session schedule:<job> --timeout <timeout> -- <program> <args...>`,
never the program itself. The gate's policy allows or refuses the command, the gate kills the
command's whole process tree at the timeout, and it writes one audit line per command in its
state directory (`%LocalAppData%\adanext-exec\audit` on Windows, `~/.local/state/adanext-exec/audit`
or `$XDG_STATE_HOME` on Linux, `~/Library/Application Support/adanext-exec/audit` on macOS).

Settings:

```json
"exec": {
  "path": "adanext-exec",
  "policy": "/absolute/path/to/policy.json"
}
```

`path` is the binary, looked up in `PATH` when it is a name (default `adanext-exec`); on Windows
it may not be a batch file. `policy` is an optional policy file and must be an absolute path;
without it the gate uses its own default (`policy.json` in its config directory, or its built-in
rules). The policy has no one to ask: a command the policy answers `ask` about is refused, as a
refusal is.

Before each command Ada asks the gate for a decision on a harmless command
(`adanext-exec check --json`) and runs nothing when the binary is missing, does not answer
`adanext-exec/1`, or cannot use the policy. There is no setting that starts a script without the
gate.

A gate code counts as the gate's only when the gate's own message ends the command's standard
error, or, for 124, when the command ran its whole timeout: a script may exit with the same codes
itself. The audit line is the record of what happened.

Ada waits ten seconds past the timeout for the gate to stop the script and write its audit line,
then kills the gate's process tree itself.

### What text matching cannot stop

The gate reads the command line Ada hands it, as text, and nothing else: not the files the
command names, and not what the program does once it runs. So a policy does not stop:

- **A script or program that does the refused thing itself.** `my-check --brief` is judged
  as those words, whatever the program does.
- **The same action by another route.** A program that pushes, publishes or deletes through
  a library or an API instead of the command a rule names, or a command put together while the
  script runs (decoded, downloaded or computed), never shows the text a rule matches.
- **A file reached by another name.** A secret file is recognised by its name on the command
  line, not through a link or a Windows short name that leads to it.
- **Anything an allowed command does while it runs.** It reads what its account can read and,
  unless the job is isolated, reaches what its account can reach.

What holds then is the operating system: the account the command runs as, the container, the
firewall. That is what [isolation](#isolation) is for.

## Environment

Every process Ada starts gets an allowlist of variables, never Ada's whole environment, so a
key or token reaches a program only when that program is named as needing it:

| Program | Gets |
|---|---|
| Script jobs, learning's git, MCP servers | The system variables a program needs to start and find its files: `PATH`, `PATHEXT`, `SystemRoot`, `SystemDrive`, `windir`, `ComSpec`, `TEMP`, `TMP`, `TMPDIR`, `HOME`, `USERPROFILE`, `APPDATA`, `LOCALAPPDATA`, `LANG`, `LC_ALL`. An MCP server also gets the `env` its settings give it; git also gets `LC_ALL=C`; the gate also gets `XDG_CONFIG_HOME` and `XDG_STATE_HOME`. |
| A channel plugin | The system variables and its own `secret_env`. |
| The browser opened for an HTTP MCP server's sign-in (Windows) | The system variables and the names Windows sets for every logon (the user, the computer, the program folders), since the browser keeps its environment for what you open from it later. Its command line carries only a temporary loopback address. |
| hrn | The system variables; what hrn passes to the agents it runs (the user, the terminal, proxies, where each agent and toolchain keeps its files, Windows' program folders, the gemini and agy project and login settings, the claude model names); its own `HRN_` settings and Git Credential Manager's `GCM_` settings; `HRN_TENANT_TOKEN` and `HRN_SERVER_URL` for knowledge search; and `CLAUDE_CODE_OAUTH_TOKEN`, the claude plan login. Only with `allow_metered`: the API keys (`ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `GEMINI_API_KEY`, `GOOGLE_API_KEY`) and where claude would send a per-token key (`ANTHROPIC_BASE_URL`, the Bedrock, Vertex and Foundry addresses, regions and profiles). |

Every configured `api_key_env` is removed from hrn, script jobs, channel plugins and the
sign-in browser. MCP servers and learning's git get the system variables above whatever is
configured (git sets its own `LC_ALL`), and the gate gets `XDG_CONFIG_HOME` and
`XDG_STATE_HOME`, so Ada refuses an `api_key_env` that names one of them, compared without
case on every system.
An `HRN_` name that looks like a
credential (`TOKEN`, `KEY`, `SECRET`, `PASSWORD`, `CREDENTIAL`, `AUTH`) or holds an address
(`_URL`), and a `GCM_` name that hrn would keep from its agents (one ending `_TOKEN`, `_KEY`,
`_PAT` or `_AUTH`, or holding `SECRET`, `PASSWORD` or `PRIVATE_KEY`), does not reach
hrn, apart from the two above, so `HRN_OPERATOR_TOKEN`, `HRN_WORKER_TOKEN` and a database
address stay with Ada. hrn's names compare without case on every system, as hrn compares them;
the other programs' compare without case on Windows only.

A channel's token reaches its own plugin only: a manifest whose `secret_env` names any variable
in the lists above, any that a container runtime reads (`DOCKER_HOST`, `DOCKER_CONTEXT`,
`DOCKER_CONFIG`, `DOCKER_CERT_PATH`, `DOCKER_TLS_VERIFY`, `CONTAINER_HOST`, `CONTAINERS_CONF`,
`XDG_RUNTIME_DIR`, `XDG_DATA_HOME`), or any `HRN_`, `GCM_` or `LC_` name, is refused, and so are two channels
whose manifests name the same `secret_env`: neither starts. Other variables you set for
yourself, such as a token for another tool, reach none of these programs.

## Isolation

Scheduled script jobs can run isolated, in a container or as a low-privilege account;
delegations from a chat channel, the desktop pages or a schedule are then refused, and `ada serve` skips its
knowledge review. The container setting:

```json
"isolation": {
  "mode": "container",
  "runtime": "docker",
  "image": "alpine:3.22",
  "gate": "/absolute/path/to/linux/adanext-exec",
  "write": false,
  "egress": "ada",
  "proxy": "/absolute/path/to/static/linux/ada"
}
```

`egress` is empty (no network), `ada` (Ada's own proxy, `proxy` below) or `gate` (the gate's
proxy, which also audits each connection); in user mode it works with firewall rules you set up
(see [Hosts for a user-mode job](#hosts-for-a-user-mode-job)), and `proxy_port` sets the
proxy's loopback port there.

`mode` is `none` (the default), `container` or `user`. In container mode:

- **Script jobs** run in a fresh container of `image` (it needs a shell and the script's own
  tools, and must already be on the host: Ada never pulls one), started with `runtime` (`docker` or `podman`, by name or path). The container sees
  only the job's work folder, at `/work`, read-only unless `write` is `true`. Its root file
  system is read-only, apart from a scratch `/tmp`. It has no network unless its job lists
  hosts (below), no capabilities, no privilege escalation, at most 256 processes, and it never
  runs as root.
- **Hosts a job may reach.** A script job can list hosts (`ada schedule add -host
  api.example.com -host '*.example.net' ...`): an exact name, or `*.` and a domain of at least
  two labels, which matches exactly one label before it (`*.example.net` matches
  `eu.example.net`, not `a.b.example.net`). With `egress` set to `ada`, the job's containers
  join an internal network of their own, with no route anywhere and no outside name lookups.
  An internal network alone still leads to this computer, through its bridge's address, so
  `egress` needs Docker Engine 28 or later (asked of the daemon itself), whose isolated mode
  gives the bridge no address here, and Ada checks it: a network on which this computer has an
  address is refused. CI checks on Docker Engine that the job reaches neither the outside, nor
  outside names, nor a service listening on the host, and that a plain internal network is
  refused. Their only
  way out is a second container running Ada's own proxy, which opens HTTPS tunnels (`CONNECT`
  to port 443) to the listed hosts and nothing else, and only to the public addresses their
  names resolve to: a listed name that leads to a private, loopback or link-local address is
  refused, so it cannot reach the host or your network. The job gets `HTTPS_PROXY` and its
  kin pointing at the proxy; a program that ignores them reaches nothing. What the proxy
  refused is added to the job's output. The proxy's container runs `proxy`, a Linux `ada`
  built with `CGO_ENABLED=0` (on Linux Ada itself when `proxy` is empty, if it was built so),
  in `image`, read-only, without capabilities, as nobody, on a second network of its own that
  only it joins. Ada removes both networks and the proxy after the job; if Ada stopped during a
  job, the next script job removes them. A job that lists hosts is refused, and does not run,
  when `egress` is empty or the mode is `none`, since nothing would hold it to them.
- **The gate as the proxy.** With `egress` set to `gate`, the proxy's container runs the gate
  itself (`adanext-exec egress`, from the same `gate` or `exec.path` the job's commands use;
  `proxy` must then be empty) with the same networks, limits and host rule. It also writes an
  audit line for each connection: refused, opened and closed (with its bytes), into a folder of
  its own, which Ada appends to the gate's kept audit after the job, as for the job's own
  containers. It runs as the job's containers do, so it can write that folder, and a tunnel it
  cannot audit is refused. It needs an adanext-exec that has `egress`; an older one ends at once
  and the job is refused with its message.
- **The gate runs inside the container.** Ada mounts adanext-exec into it, read-only: `gate`,
  or `exec.path` when `gate` is empty. The policy is `exec.policy`, or the user's default
  policy file (`adanext-exec/policy.json` in the user's config folder) when that is empty, also
  mounted read-only; with neither, the gate's built-in rules apply. So the policy judges the script's own command, and the timeout stops its whole
  tree in there. The handshake runs in a container of its own first, so a missing image or
  runtime fails the job before the script starts. Each container writes its audit lines to a
  folder of its own; afterwards Ada appends them to `schedule/gate-state/adanext-exec/audit` in
  its data directory, not the gate's usual state directory, and removes both containers. A
  container or audit folder it could not clean up is reported in the job's output, and a
  container it could not remove is tried again with the next script job. If Ada
  stopped during a job, the next script job removes that job's container and keeps its audit
  lines, once.
- **Delegated hrn runs** started from a chat channel, the desktop pages or a schedule are refused: hrn needs a
  model's network and its agent programs, which an isolated run does not have yet. A
  delegation from `ada chat` at this computer runs as before. One asked for on the
  [desktop pages](desktop.md) is refused like a chat's: they continue the chats' session.
- **The knowledge review** of `ada serve`, the sweep that proposes
  [project knowledge](learning.md#project-knowledge-from-delegated-runs), is skipped for the
  same reason, in container and in user mode: it would start an hrn run on this computer,
  outside the isolation. When the sweep is on (`learning.propose_every`) and the knowledge
  review is configured, `ada serve` prints one diagnostic naming the mode when it starts.
  The fact and skill reviews of the sweep still run. The skill review starts no hrn run: it
  reads the finished run's record with `hrn show --json` and the repository with git, and
  asks Ada's own chat provider (see
  [Skills from delegated runs](learning.md#skills-from-delegated-runs)). The delegated runs
  stay pending, and `ada learn propose` at this computer reviews them as before. This lasts
  until hrn can run through the gate and its proxy (cristiangirlea/harness#1015).

Container mode needs a Linux host with a rootful Docker, or podman (Ada adds
`--userns=keep-id`). Hosts for a job need Docker Engine: `egress` is refused under podman, whose
internal network either keeps an address on this computer or keeps its bridge where Ada cannot
check it. The gate checks that its policy and audit folder belong to the user it
runs as. A Linux host's bind mounts keep the user's ids; Docker Desktop's on Windows and macOS
show every file as root's, so there the gate refuses and nothing runs.

### A low-privilege account

`user` mode runs script jobs as a second account that cannot reach your files. On Linux and
macOS Ada starts the gate as that account through `sudo`, as described first; Windows has its
own part below.

```json
"exec": { "path": "/usr/local/bin/adanext-exec", "policy": "/etc/adanext-exec/policy.json" },
"isolation": {
  "mode": "user",
  "account": "ada-work",
  "work": "/srv/ada-work",
  "write": false
}
```

- **The gate runs as the account.** Ada starts it with `sudo -n -H -u <account>`, so the policy
  judges the script, and the gate's timeout stops the script's whole tree, as the user the
  script runs as. Ada cannot signal that account's processes itself: a job it cancels is
  stopped by asking the gate, and the gate's own timeout is the backstop.
- **The script cannot change what judges it.** `exec.policy` is required, and it and the gate
  must be root's, in folders only root can write, all the way up; Ada checks before every job
  and names both by their real paths. `sudo` itself must be the system's: root's, setuid, in
  folders only root can write. The gate must be a build that reads a policy root owns (after
  v0.1.0).
- **The work folder is `isolation.work`**, not `<data_dir>/schedule/work`: a folder outside
  your home that the account can read. With `write` off the account must not be able to write
  it or anything in it, including what an earlier job left there while `write` was on (Ada
  reads the folder before each job, and refuses one of more than 20000 entries); with
  `write` on it must be able to write the folder. The account must not be able to write any
  folder above it either.
- **The account must not reach your files.** Ada refuses to run a job when the account can
  enter or list your home or Ada's data directory, or when it is in root's group. Your home
  is `$HOME` and, where it differs and is yours, the one the system records for your user. Keep it out
  of every group that gives more than its own files: administrators, sudo users, a container
  runtime's group.
- Ada passes sudo only `PATH`, `LANG` and `LC_ALL`; sudo then sets the script's environment by
  its own rules, which on most Linux systems replace `PATH` too. The gate keeps its audit in
  the account's own state folder, not in Ada's data directory.

You set it up once, as an administrator; Ada never creates accounts or changes sudo rules. On
Linux, with `you` as the account running Ada:

```sh
sudo useradd --system --create-home ada-work
sudo install -d -o root -g root -m 755 /etc/adanext-exec
sudo install -o root -g root -m 755 "$(command -v adanext-exec)" /usr/local/bin/adanext-exec
echo '{"version":1}' | sudo tee /etc/adanext-exec/policy.json >/dev/null
sudo install -d -o you -g ada-work -m 750 /srv/ada-work
echo 'you ALL=(ada-work) NOPASSWD: /usr/local/bin/adanext-exec' | sudo tee /etc/sudoers.d/ada-work >/dev/null
sudo chmod 440 /etc/sudoers.d/ada-work && sudo visudo -c
chmod 750 "$HOME"
```

On macOS create the account in System Settings (a standard user) or with `sysadminctl`, and
use group `wheel` in place of `root`. The account gets no group of its own there, so make one
for the work folder and use it in place of `ada-work` in the `install -d` line:

```sh
sudo dseditgroup -o create ada-work-files
sudo dseditgroup -o edit -a ada-work -t user ada-work-files
sudo install -d -o you -g ada-work-files -m 750 /srv/ada-work
```

Close your home with `chmod 700 ~`: every account there is in the `staff` group, which a home
folder lets in by default. On either system the gate needs a folder only root can write; where
`/usr/local/bin` belongs to your user, as a package manager may leave it, put the gate elsewhere,
such as `/opt/adanext-exec/bin`. A job that fails with "a password is required" means the sudo
rule does not name the gate's real path.

#### On Windows

```json
"exec": { "path": "C:\\ProgramData\\adanext-exec\\adanext-exec.exe", "policy": "C:\\ProgramData\\adanext-exec\\policy.json" },
"isolation": { "mode": "user", "account": "ada-work", "work": "C:\\ada-work", "write": false }
```

- **The gate runs as the account.** Ada's own program is the launcher: `ada run-as` starts the
  gate as the local account with the account's password, in a job that ends the script's whole
  tree when the launcher ends. So the policy judges the script and the gate's timeout stops its
  tree as the account, and a job Ada cancels ends with the launcher. The script gets the
  account's own profile and environment, nothing of yours, and a desktop of its own on a
  window station away from yours, so it cannot see your screen or clipboard or type into your
  windows. Jobs of one logon session share that station.
- **The password is kept once, by you.** `ada isolation password ada-work` reads it from
  standard input (not shown at a terminal, never an argument) and keeps it in your user's
  Windows credential store; `ada isolation forget ada-work` removes it. Ada reads it for each
  job and never prints it or passes it on a command line.
- **Ada asks Windows what the account may do.** Before every job it logs the account on and
  checks, with the account's own rights and groups, that it can change none of the gate, the
  policy and Ada's own program (the file, the folder it is in, and every folder above), that
  it can run the gate and read the policy and the work folder, and that it has no right at all
  on your profile folder or Ada's data directory. With `write` off it must not be able to
  change the work folder or anything in it (at most 20000 entries; a link or junction in it
  is not followed, so what it leads to is outside the check); with `write` on it must be
  able to add files there; either way it must not be able to rename or empty a folder above
  it. An account that is yours, or in Administrators or Backup Operators, or that holds a
  privilege a standard account does not (backup, restore, take ownership, debug and the
  like), or whose logon Windows filters because an elevation would give it more, is refused.
  Every path is first resolved to where it finally leads, through links and junctions: that
  place is what Ada checks, folder by folder, and what runs. A volume mounted at a folder needs
  a drive letter. For your profile and Ada's data directory the path as it is named is checked
  too: the account must not be able to change a folder or a junction on it.
- `exec.policy` is required, as on the other systems, and the gate keeps its audit in the
  account's own profile.

You set it up once, in an administrator's PowerShell; Ada never creates accounts or changes
access lists:

```powershell
New-LocalUser -Name ada-work -Password (Read-Host -AsSecureString 'Password') -AccountNeverExpires -PasswordNeverExpires
Add-LocalGroupMember -Group Users -Member ada-work
New-Item -ItemType Directory C:\ProgramData\adanext-exec, C:\ada-work
Copy-Item (Get-Command adanext-exec).Source C:\ProgramData\adanext-exec\adanext-exec.exe
'{"version":1}' | Set-Content -Encoding ascii C:\ProgramData\adanext-exec\policy.json
icacls C:\ProgramData\adanext-exec /inheritance:r /grant '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-545:(OI)(CI)RX'
icacls C:\ada-work /inheritance:r /grant '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-18:(OI)(CI)F' 'you:(OI)(CI)M' 'ada-work:(OI)(CI)RX'
```

Then, as yourself, run `ada isolation password ada-work` and type the same password. The
`/inheritance:r` matters: a folder made under `C:\ProgramData` otherwise lets every user add
files to it, and Ada refuses a gate in such a folder. For `write` on, give the account
`(OI)(CI)M` on the work folder in place of `RX`.

#### Hosts for a user-mode job

A job that lists hosts runs in user mode only with `egress` set, and only you can hold the
account to them: Ada runs the proxy, and firewall rules you set up keep the account's own
connections from everything else. Ada cannot check those rules, and `ada schedule add` says so
for a job with hosts. Without them the account keeps
all of its network access, and the proxy is only a convenience.

```json
"isolation": { "mode": "user", "account": "ada-work", "work": "/srv/ada-work", "egress": "ada", "proxy_port": 3128 }
```

- **The proxy listens on loopback** at `127.0.0.1:<proxy_port>` (3128 when it is 0) while the
  job runs, and stops when it ends. It is the same proxy as in container mode, with the same
  host rule: HTTPS tunnels to the listed hosts, to public addresses only. With `egress` set to
  `ada` it runs inside Ada. With `gate`, Ada starts the gate's (`adanext-exec egress`, from
  `exec.path`) as you, in a process tree that ends with Ada; its audit lines go to a folder of
  its own in Ada's data directory, where the account cannot reach them, and Ada appends them to
  the gate's kept audit after the job, at most 1 MiB, as for a container. If the port is
  taken, the job is refused. Any program on this computer can use the proxy while it runs, but
  only for the job's hosts.
- **Choose a port nothing else listens on**, and keep it so: the rules below let the account
  reach that port whether Ada's proxy holds it or not, so a proxy or another service there
  would serve the account between jobs. Check with `ss -ltn` on Linux, `lsof -iTCP -sTCP:LISTEN`
  on macOS, or `Get-NetTCPConnection -State Listen` on Windows.
- **The account learns the proxy's address** from `HTTPS_PROXY` and its kin. On Linux and macOS
  Ada sets them for the gate, and `sudo` passes them on only where its rules keep them. On
  Windows the account's own environment holds them: set them once as the account.
- **Firewall rules allow the account's own connections to the proxy's port and nothing else.**

On Linux (these rules last until a restart; keep them with your distribution's firewall
service):

```sh
sudo iptables -I OUTPUT 1 -m owner --uid-owner ada-work -j REJECT
sudo iptables -I OUTPUT 1 -m owner --uid-owner ada-work -d 127.0.0.1 -p tcp --dport 3128 -j ACCEPT
sudo ip6tables -I OUTPUT 1 -m owner --uid-owner ada-work -j REJECT
echo 'Defaults>ada-work env_keep += "HTTPS_PROXY https_proxy HTTP_PROXY http_proxy ALL_PROXY all_proxy"' | sudo tee /etc/sudoers.d/ada-egress >/dev/null
sudo chmod 440 /etc/sudoers.d/ada-egress && sudo visudo -c
```

On macOS, with pf (until a restart; add the two rules to `/etc/pf.conf` to keep them), and the
same `sudo` rule:

```sh
printf 'pass out quick proto tcp from any to 127.0.0.1 port 3128 user ada-work\nblock return out quick proto { tcp udp } user ada-work\n' | sudo pfctl -a com.apple/ada-egress -f -
sudo pfctl -E
```

On Windows, in an administrator's PowerShell (the rule does nothing while Windows Defender
Firewall is off for a profile, or another product has taken its place; `Get-NetFirewallProfile`
shows which are on), then once as the account (`runas /user:ada-work powershell`):

```powershell
Set-NetFirewallProfile -All -Enabled True
$sid = (Get-LocalUser -Name ada-work).SID.Value
New-NetFirewallRule -DisplayName 'ada-work has no network' -Direction Outbound -Action Block -LocalUser "D:(A;;CC;;;$sid)"
```

```powershell
[Environment]::SetEnvironmentVariable('HTTPS_PROXY', 'http://127.0.0.1:3128', 'User')
```

What these rules do not hold back is listed under [What it does not cover
yet](#what-it-does-not-cover-yet).

## What it does not cover yet

- The gate's matching is textual: it stops plausible accidents, not a determined program
  (see [What text matching cannot stop](#what-text-matching-cannot-stop)). Without isolation
  a script runs with the OS permissions of the account running Ada.
- Isolation covers script jobs. Ada's own tools and its connections to model providers and
  HTTP MCP servers run inside Ada, as you, in every mode: the read roots, the approvals and
  each tool's own checks limit them, and the egress proxy is not in their way.
- On Linux and macOS the account checks read permission bits, not access lists: an access-list
  entry that lets the account into your home, or lets it write the gate or the policy, is not
  seen.
- On Windows any program running as you can read the account's password from your credential
  store, as it can read your other files. Ada checks your profile folder and its data
  directory themselves, not every file inside: Windows lets an account pass through a folder it
  cannot list, so a file in there whose own access list names the account or everyone stays
  reachable. Integrity labels are not read.
- On Windows the job that ends a script's tree holds what the script starts itself. A program
  it has Windows start for it, through the task scheduler or the management service, is not
  in the job and outlives a timeout or a cancel, still as the account.
- On Windows a job's command, together with the gate's own arguments, can be at most 1023
  characters: that is what Windows starts as another account. A longer one is refused; put the
  work in a script file and run that.
- In user mode the script runs as the same account as the gate, so it can change that account's
  audit lines, and Ada does not copy them into its data directory. The account keeps its network
  access unless your firewall rules take it away, which Ada cannot check, and can read whatever
  the system lets every user read.
- In user mode with `egress: gate` the proxy's audit folder has no size limit while the job
  runs, so a job that opens many tunnels can fill the disk that holds Ada's data directory. Ada
  keeps at most 1 MiB of it, as for a container.
- In container mode the script runs as the same user as the gate inside, so it can add, change or
  delete lines in its own call's audit folder. That folder is a writable folder on the host even
  with `write: false`, with no size limit, so a script can fill the disk that holds Ada's data
  directory. Ada keeps only the gate's day files from it, at most 1 MiB per call or per proxy,
  and says so in the job's output and Ada's log when it had to leave the rest; read those
  lines as the gate's record of that container, not as proof.
- Ada's delegation tool does not yet require the hrn command gate. The protocol client can
  request it per task, check the selected backend and mode before sending the task, and
  verify the acknowledgement. This handshake does not isolate hrn or gate MCP tools.
  Delegations from outside remain refused when isolation is enabled.
- Without isolation, a program still runs as the account running Ada and can read the files
  that account can, including where a token is kept on disk. In container or user mode a script
  job cannot. In container mode a job reaches only the hosts it lists, over HTTPS; in user mode
  the account's network is limited only by the firewall rules you set up.
- In user mode the firewall rules hold back the account's own connections, not what other
  programs do on its behalf. The system's name lookup service (systemd-resolved or nscd on
  Linux, mDNSResponder on macOS, the DNS Client on Windows) looks names up for any account, so
  a job can still send data out in the names it asks for; so can any other local service that
  talks to the network for whoever asks. On macOS the pf rules cover TCP and UDP only, not
  ICMP. On Windows the firewall does not filter loopback, so the account still reaches every
  service listening on this computer's loopback, and `egress: gate` needs Ada to run
  unelevated, as the gate refuses to run elevated.
- In user mode on Windows Ada ends the gate's proxy without asking it first, so a tunnel still
  open as the job ends may lack its closed line. On macOS and the other Unix systems but Linux, a
  gate's proxy left by an Ada that
  stopped during a job runs on until it next writes, and holds the port until then; the next
  job with hosts is refused, saying so.
- The egress proxy checks names, not what is sent: a listed host that relays traffic elsewhere,
  or accepts uploads, is as far as the job can reach. Each name is looked up once per tunnel
  and the address it gave is the one dialled.
- Channel plugins are not isolated work: they run as the user. With a channel's `egress` set,
  a plugin goes through a proxy that reaches only its manifest's hosts, but it is held there
  only as far as it uses that proxy, which the adanext-channels plugins do; nothing on the
  computer stops a plugin that dials out itself. Without `egress`, a plugin connects directly
  (see [Chat channels](channels.md)).
- Ada's own git commands for learning (fixed arguments, repository hooks turned off), the
  programs it keeps running (MCP servers, channel plugins) and the browser it opens for an
  HTTP MCP server's sign-in are started directly. They are programs Ada is configured to run,
  not commands a chat or a job writes.
