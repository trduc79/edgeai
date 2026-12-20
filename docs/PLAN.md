# PLAN: portable profiles and Edge as a deployable node

Status: **proposal**, not implemented. Owner: TBD. Reviewers needed: engineering, IT security, compliance.

Revision 2: **secret-free by design.** edgeai never reads, copies, moves or decrypts browser secrets: cookies, passwords, payment data, site tokens, encryption keys. A copied profile is made as portable as possible *without* them, and every portable target signs in by itself (Revision 4 adds the same-machine local exact clone as the one exception).

Revision 3: **one lowered line, more portability, harder packages.** A *source* profile is still never touched for secrets. The one exception is the instance edgeai itself created on a node: its own state may be snapshotted and restored on another node of the same trust domain, under explicit controls (§4.5). Packages gain authenticity, anti-rollback and extraction hardening (§6.4); templates gain `adopt`, `snapshot`/`restore` and delta exports.

Revision 4: **local exact clone.** A clone on the **same machine and same OS user** (same crypto domain) is an **exact full copy**, not stripped: cookies, passwords, site storage and `os_crypt` stay, so existing sign-ins work immediately. Every clone that crosses a machine, user, OS/container or goes through a template/package/node stays secret-free as in Revisions 2–3. A local exact clone is never exported or packaged.

## 1. Goal

Today edgeai can copy a local Edge profile into a clone folder on the same Windows machine and drive it. This plan covers three further steps:

1. **Portable profiles.** A copied profile becomes a **portable template**: secret-free, OS-neutral, path-free and versioned. It can start on another Windows machine, a Linux VM or a container with no fix-up beyond signing in.
2. **Profiles that edgeai owns.** Besides attaching to or cloning a local profile, edgeai can **create its own profile** from scratch, with a known layout and settings.
3. **Edge as a node.** "Edge + edgeai + one or more profiles" becomes a unit that runs anywhere: a laptop, a VM, a Docker container, a Kubernetes pod. It exposes the same commands (CLI, MCP, WebDriver, portal) remotely, and can later join a hub that routes requests to many nodes.

Rules this plan never breaks:

- **A secret only stays on its own machine.** A **local clone** on the same machine and same OS user (same crypto domain as the source profile) is an **exact copy** of the profile, including cookies, `Login Data`, `Web Data`, site storage and `os_crypt`; nothing is stripped, so sign-ins persist. It never leaves that machine, is never packaged, exported, synced or restored elsewhere, and is not offered to nodes.
- **No secret is taken out of a browser edgeai did not create — for any portable target.** For a template, package, `adopt`, cross-machine/cross-user clone or node, edgeai copies no cookie, password, card or site-storage file and no `os_crypt` key. It never reads them through CDP for export either, so there is no `Storage.getCookies` export, and no DPAPI, Keychain or app-bound decryption. The only other exception is an instance edgeai created on a node, moved as an opaque snapshot under §4.5.
- **Every portable target signs in by itself.** A human signs in with an identity approved for that purpose, and the identity provider's own policies (Conditional Access, MFA, device rules) apply to that sign-in as usual.
- No workaround for Conditional Access, device compliance, token protection or `RemoteDebuggingAllowed`.
- No public, internet-facing browser service.

---

## 2. Where we are today (code facts)

| Area | Current behaviour | Why it blocks portability or compliance |
|---|---|---|
| Copy | [clone.go](../internal/hub/clone.go) `copyProfile` mirrors the whole profile with `robocopy /MIR` (only caches skipped); refuses non-Windows | **Copies `Network/Cookies`, `Login Data`, `Web Data` and `os_crypt`** (DPAPI-bound secrets); Windows only; no package |
| Copy script | [Start-EdgeClone.ps1](../scripts/Start-EdgeClone.ps1) does the same mirror | same |
| Source | Always Edge's default user-data-dir (`cdp.DefaultUserDataDir`) | Can only clone a local installed profile |
| Layout | Clone keeps the source folder name (`Default`, `Profile N`) and the source `Local State` | Machine and user details travel; the name differs per source |
| Launch | `startClone` builds Windows-oriented flags; `edgeExe` looks in fixed install paths | No headless/Xvfb, no container flags, no `EDGEAI_EDGE_PATH` |
| Running-port discovery | `portFromProcesses` runs PowerShell `Get-CimInstance` | Windows only |
| Registry | `~/.edgeai/profiles.json` stores absolute `UserDataDir` and `Port` | Paths are machine-specific |
| Orchestrator | 3 processes, OS file lock, binds `127.0.0.1`, Host header must be `127.0.0.1:<port>` | Cannot be reached from outside a pod; the 3-process group duplicates what Kubernetes already does |
| MCP | JSON-RPC over **stdio** only ([server.go](../internal/mcp/server.go)) | A remote AI client cannot reach a node |
| Sign-in | Human signs in in a visible Edge window | A container has no screen |
| Release | CI already cross-compiles `linux/amd64` | Good: the binary side of a Linux node exists |

The first two rows are a **compliance change** for every portable copy, not just a portability change: the template/extract path must stop copying secret stores (§4, Phase 1). The existing full mirror remains the rule **only** for a local clone on the same machine and OS user (Revision 4, §4.3), where DPAPI keys are still valid; such a clone is fenced off from export and packaging.

---

## 3. Concepts and vocabulary

Today "node" in the code means *one process of the orchestrator group*. To avoid a clash:

- **Process**: one of the orchestrator group's processes (what `nodes/` heartbeats track today). Rename internally over time.
- **Edge node** (or **node**): a running Edge with edgeai in front of it, hosting one or more profiles, somewhere (laptop, VM, pod).
- **Hub**: optional control plane that knows many nodes and routes requests by profile (§9, later phase).

The key idea, borrowed from container images:

| Term | What it is | Has secrets? | Portable? | Analogy |
|---|---|---|---|---|
| **Template** | secret-free, canonical, path-free profile content made from a copy or created empty (§5) | **never** | yes, by construction | image |
| **Instance** | a user-data-dir Edge has actually run on: its own `os_crypt` key, cookies, sign-ins, caches | yes, created **on that machine by Edge** | only as an opaque node→node snapshot (§4.5) | container |
| **Package** | one file `<name>.edgeprofile` = a template + manifest, optionally encrypted (§6) | never | yes | image tarball |

- `local clone` = **exact copy** of a local Edge profile into a clone folder on the **same machine and same OS user** (same crypto domain), then launch it. Cookies, passwords, site storage and `os_crypt` are copied as-is; nothing is stripped. It is machine-bound and never portable.
- `portable clone` = **extract** a secret-free template from a local Edge profile, then **instantiate** it on the target; used for every other machine, user, OS, container or node, and for packages.
- Moving a profile = move the **template** (folder or package), then instantiate on the target and sign in there. A node failover may instead restore the instance's own volume (§4.5).
- Keeping changes = **commit**: re-extract the template from an instance with the same secret-free rules (§5.6).

Profile kinds:

| Kind | Where it comes from | Exists today | Portable form |
|---|---|---|---|
| `attach` | the user's own running Edge | yes | none (never moved) |
| `local-clone` | exact full copy of a local Edge profile, same machine and OS user | yes (kept as-is, Revision 4) | **never** (machine-bound; never exported or packaged) |
| `clone` | template extracted from a local Edge profile, plus a local instance | yes (changes: secret-free) | its template |
| `managed` | **created by edgeai**, empty template with policies | **new** | its template |
| `imported` | instance made from a package | **new** | its template |
| `endpoint` | an Edge someone else started | yes | n/a |

---

## 4. What a profile contains and what we take

### 4.1 Contents of an Edge profile

| Data | Files | Secret or credential? | Machine/OS-bound? | Taken into template? | Taken into local exact clone? |
|---|---|---|---|---|---|
| Encryption key | `Local State` `os_crypt.*` | **yes** | DPAPI / Keychain / keyring | **never** | **yes** (same DPAPI user+machine keeps it valid) |
| Cookies | `Network/Cookies` | **yes** | encrypted with that key | **never** | **yes** |
| Passwords, cards, addresses | `Login Data*`, `Web Data`, `Account Web Data` | **yes** | encrypted | **never** | **yes** |
| Site storage | `Local Storage`, `Session Storage`, `IndexedDB`, `Service Worker`, `File System`, `blob_storage`, `Shared Storage`, `WebStorage` | **yes**: MSAL and other SPAs keep tokens here | no | **never** | **yes** |
| Extension data | `Local Extension Settings`, `Sync Extension Settings`, `Extension State`, `Managed Extension Settings` | can be (password managers, API keys) | no | **never** | **yes** |
| Network identity | `Network Persistent State`, `TransportSecurity`, `Trust Tokens`, `Reporting and NEL`, `SharedDictionary` | partly | yes | never (regenerated) | yes (exact copy) |
| Account / sync / push | `Sync Data*`, `GCM Store`, `Accounts`, `AutofillStrikeDatabase`, Edge `EdgeEDrop`, wallet data | yes / account-bound | yes | never | yes (exact copy) |
| Device identity | Windows WAM / PRT (Entra SSO) | yes | **never leaves the device** | never (outside the profile anyway) | never (outside the profile anyway) |
| Protected prefs | `Secure Preferences` | no | MACs seeded by a machine id | never (regenerated) | yes (same machine) |
| Bookmarks | `Bookmarks` (JSON) | URLs *may* carry tokens | no | **yes**, scrubbed (§5.3) | yes (exact copy) |
| Settings | `Preferences` (JSON) | some keys hold paths, device ids, account data | partly | **yes**, allow-listed keys only (§5.3) | yes (exact copy) |
| Spelling | `Custom Dictionary.txt` | no | no | yes | yes |
| History | `History`, `Favicons`, `Top Sites`, `Shortcuts`, Edge `Collections` | URLs *may* carry tokens | no | **opt-in** layer (§4.2) | yes (exact copy) |
| Extensions (code) | `Extensions/<id>/<version>` | no (code only) | no | **as a list**; files opt-in | yes (exact copy) |
| Open tabs | `Sessions/` (binary, URLs) | URLs may carry tokens | no | **opt-in**, as a scrubbed URL list (§5.3) | yes (exact copy) |
| Caches, dumps, metrics | `Cache`, `Code Cache`, `GPUCache`, `Crashpad`, `BrowserMetrics`, … | no | yes | never (regenerated) | skipped (regenerated; mirrors existing `robocopy` cache exclusion) |

The **local exact clone** column applies only when source and clone are on the same machine and same OS user; it never applies to a template, package, another user, another machine, a container or a node. A local exact clone's folder is flagged in `profiles.json` as machine-bound and export/package/commit/snapshot commands refuse it as a source.

### 4.2 Layers

The template is built from an **allow-list**, never a deny-list. A file a future Edge version adds is left out until someone reviews it and adds it to the list. That is what keeps "never copy a secret" true over time.

| Layer | Contains | Default |
|---|---|---|
| `base` | generated `Local State` (§5.2), filtered `Preferences`, scrubbed `Bookmarks`, `Custom Dictionary.txt`, `extensions.json` (ids, versions, source), `policies.json` | always |
| `history` | `History`, `Favicons`, `Top Sites`, `Shortcuts`, Edge `Collections` | **off**: opt-in `--with-history`. URLs can contain tokens (signed links, OAuth codes, magic links) and SQLite cannot be scrubbed without a SQLite library (§5.3) |
| `tabs` | `tabs.json`: URLs of the open tabs, scrubbed | off: opt-in `--with-tabs` |
| `extension-files` | packed `Extensions/<id>/<version>` folders, code only, no extension data | off: opt-in for targets with no extension store access |

There is no `vault` layer, no `sessions` layer, and no site-storage layer. On the template/portable path, sign-ins and site data are always made fresh by the target; the only exception is a **local exact clone on the same machine and OS user** (§4.3), which copies the whole profile directly and is never turned into a template. An instance snapshot (§4.5) is not a template layer: it is the instance's own volume, moved only under its own controls.

### 4.3 Portability matrix

Every template moves everywhere, because nothing in it is bound to a machine. What changes per target is only what the **instance** rebuilds:

| Source → target | How | Sign-ins | What the target regenerates |
|---|---|---|---|
| Windows → **same machine, same OS user** (local clone) | **exact full copy** (no template, nothing stripped) | **kept**: cookies, storage and DPAPI `os_crypt` remain valid | only caches/dumps (skipped by the mirror); nothing secret is removed |
| Windows → other Windows machine or user | template (§5) | sign in once | key, cookies, site data, caches, protected prefs |
| Windows → Linux container | template (no paths inside) | sign in once (remote view, §8.5) | same, plus fonts/locale from the image |
| Linux → Windows / macOS | template | sign in once | same |
| Instance on node A → node B | commit (§5.6) or snapshot (§4.5) | sign in once on B (or snapshot restore where the tenant allows) | same |

The **local exact clone** requires the same machine and same OS user (DPAPI user+machine crypto domain); a different user or machine falls back to the template path. It is never portable and never exported, packaged, committed or snapshotted; extracting a template from it is allowed only through the secret-free extractor. Other environments keep the secret-free behaviour unchanged.

A pod restart is **not** a move. The instance lives on the pod's own persistent volume, so its sign-ins survive. edgeai does not copy anything to make that happen; a deliberate failover uses the snapshot path (§4.5).

### 4.4 Sign-in on the target

- On the **local exact clone** (same machine, same OS user), the existing session stays: cookies and DPAPI-bound keys still decrypt, so no new sign-in is needed. This is the only clone path that keeps sign-ins.
- On the template path, because nothing secret moves, there is nothing for Conditional Access, token protection or device-bound session credentials to reject as a replayed session. The target's sign-in is an ordinary new sign-in, evaluated by the tenant's own policies. If those policies refuse a container, that answer is final (§13). The instance-snapshot path (§4.5) can be rejected exactly like any moved session; the sign-in screen is then the fallback.
- Sign-in methods per target are in §8.5. Unattended nodes use **dedicated, IT-approved accounts**.
- Session lifetime on a node is whatever the tenant allows. Nodes report `SIGN-IN NEEDED` so an operator signs in again (§8.5).

### 4.5 Instance portability: the one lowered line

The template path is the default and needs no approval. For a **node failover** there is a second,
narrower path, because signing in again is the main cost of moving a node:

> The instance's own state may move between edgeai nodes, as an opaque encrypted volume.
> It is never merged into a person's browser, and never crosses a crypto domain.

This is not a return to copying a user's profile. The data was created by Edge on a node, for a
dedicated automation account, and edgeai treats it as an opaque blob: it does not parse, decrypt or
select cookies, and it never touches the source profile of §5.

| Condition | Why |
|---|---|
| the instance was created by edgeai (`managed` / `imported` / `clone`) | it is not a person's browsing profile |
| same crypto domain (`basic` → `basic`; `dpapi` only the same user **and** machine; `keychain` never) | no key extraction; `--password-store=basic` on Linux makes it portable (§7.5) |
| node → node in the same tenant and environment | same trust boundary; never into a browser a human uses |
| the package is encrypted **and signed**, key in KMS (§6.4) | a leaked snapshot is as bad as a leaked instance volume |
| opt-in: `EDGEAI_ALLOW_INSTANCE_MOVE=1` plus a written security approval | explicit, not a default |
| audited with source and target node | traceability |

How it is done, in order of preference:

1. **Storage snapshot** (best): Kubernetes `VolumeSnapshot` of the instance PVC, restored into the
   new pod. edgeai never sees the bytes; the storage layer and its encryption do the work. After a
   restore edgeai removes `Singleton*` / lock files, resolves relative paths, and runs `doctor`.
2. **`edgeai profile snapshot <name> -o <file>`**: with the instance closed (it is edgeai's own Edge,
   so edgeai may close it through CDP), tar the instance folder into a package encrypted with the
   package key, signed, with its crypto domain in the header. `edgeai profile restore <file> --name
   <n>` unpacks it, drops lock files, and starts it.

What this path still never does:

- decrypt DPAPI, Keychain or app-bound keys, or move a Windows instance to another user or machine;
- lift PRT / WAM tokens, or spoof device compliance for Conditional Access;
- carry a session into a browser that a human uses;
- run without the approval above.

If the tenant rejects the restored session (Conditional Access, token protection), the sign-in
screen appears as usual and the operator signs in through remote view (§8.5). The snapshot only saves
the sign-in when the tenant lets the session move, which is exactly the "bit lower" this revision
buys.

### 4.6 Moving the maximum

The maximum edgeai moves into a new profile is the whole secret-free inventory, and it can all be
enabled at once:

| What | How |
|---|---|
| bookmarks, custom dictionary, allow-listed settings | always (`base`) |
| history, favicons, top sites, shortcuts, collections | `--with-history` |
| open tab URLs (scrubbed) | `--with-tabs` |
| packed extension code | `--with-extension-files` |
| extension ids, policies, startup pages | `extensions.json`, `policies.json`, `Preferences` |

Credentials and signed-in state are not part of that maximum, by the rule in §1: cookies,
passwords, cards, site storage and encryption keys are never packaged or sent to another machine,
user, OS, container or node. They reach a new profile in one of four legitimate ways:

1. **A local exact clone on the same machine and OS user** copies the whole profile as-is,
   including cookies, passwords, site storage and `os_crypt`, so sign-ins already work. It is
   never exported or packaged (§4.3).
2. **Sign in on the target** (the normal path for any other machine/user/OS; remote view for
   nodes, §8.5). The identity provider handles MFA and device rules.
3. **Edge's own account sync**, on a personal target where the tenant allows it. The browser, not
   edgeai, moves the account data. Managed node profiles keep `SyncDisabled` (§7.4).
4. **An instance snapshot**, only for an instance edgeai created on a node, under §4.5.

`profile adopt` is the bridge for a folder that was copied by hand: it extracts the template, drops
everything secret, instantiates locally, and leaves the sign-in to the target.

---

## 5. Making a copied profile portable

The rule:

> A template holds only target-neutral data. Everything bound to a machine, user, path or secret is **left out and regenerated**, or **bound late** at launch by flags, environment and policy.

This rule governs templates, packages, `adopt`, and every clone for a different machine/user/OS/container/node. The **local exact clone** on the same machine and OS user is the explicit exception: it uses a direct full mirror (`copyProfile` / `Start-EdgeClone.ps1`) and never passes through the template pipeline. It is marked `local-clone` / machine-bound in `profiles.json` and refused by `export`, package, `commit` and `snapshot`. If a template is wanted from it, extraction runs the same secret-free pipeline.

### 5.1 Pipeline

```
 local exact clone (same machine + OS user only, §4.3):
 source profile ──► full mirror (secrets kept, DPAPI still valid) ──► local-clone folder

 portable path (any other machine/user/OS/container/node, templates, packages):
 source profile (local Edge, never modified, read-only)
        │  extract: allow-list, read-only, quiet copy (§5.4)
        ▼
 staging dir ──► sanitise (§5.3) ──► canonicalise (§5.5) ──► lint gate (§5.7) ──► template
                                                                                │
                      instantiate on any machine (§5.8): Edge creates its own   │
                      key and stores, then the template is merged in            ▼
                                                                         instance ──► sign in
                                                                                │
                                                     commit (§5.6): same pipeline, instance as source
```

Each step is a separate function in `internal/profile/`, so each can be tested on its own with fixture profiles that contain fake data only.

### 5.2 Canonical layout (OS-neutral)

```
<template>/
  template.json              manifest (§6.3)
  Local State                generated from a template, never copied (below)
  Default/                   the profile folder is ALWAYS "Default", whatever the source was called
    Preferences              filtered (§5.3)
    Bookmarks                scrubbed (§5.3)
    Custom Dictionary.txt
    History, Favicons, …     only with the history layer
  edgeai/
    extensions.json          [{id, version, source: "store"|"files", pinned}]
    policies.json            policies this profile wants at launch (§7.4)
    tabs.json                only with the tabs layer
    names.json               file-name map for cross-OS names (§5.5)
```

- **One profile folder, always `Default`.** No `--profile-directory` mapping, no `info_cache` lookups, and the same layout on every OS. The source folder name is recorded in `template.json` for reference only.
- **`Local State` is generated**, never copied. It holds `profile.last_used = "Default"` and one `profile.info_cache.Default` entry with a display name and no `user_name`, `gaia_*`, avatar path or hosted domain. It has no `os_crypt`, no `user_experience_metrics` (no shared client id), no `variations_*`, and no lab experiments. Edge adds its own target-native fields on first start.

### 5.3 Sanitise

**Preferences: allow-list of keys.** Only reviewed, portable keys are kept. Examples:

- appearance and behaviour: `browser.show_home_button`, `homepage`, `homepage_is_newtabpage`, `session.restore_on_startup`, `session.startup_urls`, vertical tabs and toolbar settings, `bookmark_bar.show_on_all_tabs`, zoom (`partition.default_zoom_level`, per-host zoom);
- language: `intl.accept_languages`, `spellcheck.dictionaries`, `translate.*` blocklists;
- `webkit.webprefs.*` fonts and sizes;
- per-site permissions under `profile.content_settings.exceptions` for: notifications, pop-ups, JavaScript, images, sound, automatic downloads, clipboard. Entries holding a file path or device id are dropped;
- extension UI: `extensions.pinned_extensions`, toolbar order.

Everything else falls back to Edge's defaults or to policy. That includes:

- `account_info`, `google.services.*` and Edge account keys;
- `sync.*`;
- `media.default_*_capture_device` (device ids);
- `download.default_directory` and `savefile.default_directory` (they become late-bound: §5.9);
- `extensions.settings` (per-extension state and paths);
- `profile.avatar_*`;
- `protection.*` and every other MAC.

The allow-list is one Go table, versioned with edgeai. Reviewing a new key means adding a line and a test.

**Bookmarks.**

- Drop `checksum` (Edge recomputes it) and `sync_metadata` (account-bound).
- Keep `guid`, the folder structure and the dates.
- Scrub URLs (see the rule below). A bookmark whose URL had something removed is kept with the cleaned URL, and the change is listed in the export report: title and the parameter names removed, never their values.

**URL scrub rule** (bookmarks, tabs; also the lint for history):

- Remove `user:password@`.
- Remove query and fragment parameters whose name matches the sensitive list: `token`, `access_token`, `id_token`, `refresh_token`, `code`, `state`, `session`, `sid`, `sig`, `signature`, `se`/`sp`/`sv` (SAS), `X-Amz-*`, `key`, `apikey`, `password`, `pwd`, `auth`, `otp`, `nonce`.
- Remove any parameter whose value looks like a JWT (`eyJ…​.…​.…`) or a long high-entropy string (≥ 32 base64/hex chars).
- Drop URLs on identity-provider hosts entirely: `login.microsoftonline.com`, `login.live.com`, `accounts.*`, SSO callback paths.

**History** (opt-in) is SQLite. edgeai stays dependency-free, so it cannot rewrite rows. Instead:

- the `history` layer needs the source Edge to be closed (a quiet copy, §5.4);
- the lint gate scans the raw file bytes for the URL patterns above (JWT shapes, SAS `sig=`, `access_token=`, IdP callback URLs). It **refuses** the layer when anything matches, and prints the host and parameter name so the user can clear those entries in Edge (`edge://history`) and run the export again.
- If later we accept one vetted pure-Go SQLite library, row-level scrubbing replaces the refusal. That is an open decision (§12).

**Tabs** (opt-in): read the open tab URLs **through CDP** (`Target.getTargets`, URLs only) from a running instance, scrub them, and write them to `tabs.json`. The binary `Sessions/` files are never copied. On the target, edgeai opens these URLs after sign-in.

**Extensions**: the template carries `extensions.json`:

- the id and version of each extension;
- whether it came from the Edge Add-ons store (installed on the target by `ExtensionInstallForcelist` or by edgeai through the store URL) or is unpacked (loaded with `--load-extension` from a path given at launch);
- the opt-in `extension-files` layer copies packed code only, never `Local Extension Settings`.

### 5.4 Quiet copy from a running source

The source is the user's own profile, and edgeai must never change it.

- `base` files (`Preferences`, `Bookmarks`, `Custom Dictionary.txt`) are small JSON/text files that Edge replaces atomically. Read each with retries, and **parse it**: a file that does not parse is torn, so read it again.
- `history` needs a closed source Edge. edgeai asks the user to close it; it never closes the user's own Edge by itself. With `--wait`, edgeai waits for the user to close it.
- A clone's or node's **instance**, which edgeai started itself, may be closed by edgeai through CDP (`Browser.close`, wait for exit), as `profiles-migrate` already does.
- A **local exact clone** mirrors the profile read-only as today (`robocopy /MIR`, caches skipped); it never modifies the source. Because secrets inside are DPAPI-bound, it is allowed only when the clone stays on the same machine and same OS user; the command refuses a target path on another machine/share or for another user, and records the crypto domain. It is flagged machine-bound so no export/package/commit/snapshot can use it as a source.

### 5.5 Canonicalise (deterministic and OS-neutral)

- **JSON re-serialised**: sorted keys, two-space indent, LF line endings, UTF-8 without BOM. The same input always gives the same bytes.
- **Tar members** in sorted order, with mtime set to the template's `created`, uid/gid 0, mode 0600 for files and 0700 for folders.
- **Template id** = SHA-256 of the canonical tar. Same content, same id. This makes templates content-addressed and diffable, and a commit that changed nothing is free.
- **File names** that one OS cannot hold are mapped:
  - `:` → `%3a`;
  - reserved Windows names (`CON`, `NUL`, …) → `_CON`;
  - trailing `.` or space → `_`;
  - case twins (Linux) are suffixed;
  - paths over 240 chars are flagged.

  The map goes into `edgeai/names.json`, so the original names come back on the original OS.

### 5.6 Commit: carry changes forward without secrets

`edgeai profile commit <instance> [--as <template>]` runs the same pipeline with the instance as its source. Bookmarks added, settings changed and extensions installed on a node can then travel to the next node, while cookies and sign-ins stay where they were made. A commit records `parent` (the previous template id) in `template.json`, so a template's history is traceable. A `local-clone` is refused as a commit source until it is rebuilt/exported through the secret-free extractor; a plain `edgeai profile extract <local-clone>/Default` produces a normal secret-free template.

### 5.7 Lint gate (blocks the export)

`edgeai profile lint <template|package>` runs automatically at the end of extract and of commit, and again at the start of instantiate. Any finding fails the step:

| Check | Fails when |
|---|---|
| allow-list | any file not in the layer allow-lists |
| crypto | an `os_crypt` key anywhere, or a value starting with the `v10` / `v11` / `v20` encrypted-blob prefixes |
| credentials | JWT shapes, `access_token`/`refresh_token`/`id_token` keys, SAS `sig=`, `X-Amz-Signature`, `Authorization`-like headers, private-key PEM headers |
| identity | email addresses, Windows SIDs, the source user name or machine name, home-folder paths |
| paths | any absolute path (`C:\…`, `\\server\…`, `/home/…`, `/Users/…`, `~`) |
| hygiene | lock files, `*-wal` / `*-journal` with content, names the target OS cannot hold |
| archive | tar members with `..`, absolute paths, drive letters, symlinks, hard links, non-regular files, or a size beyond the limit |
| template id | the canonical tar hash does not match `templateId` |
| names map | `names.json` maps to a path outside the template |

The lint prints **where** each finding is (file, JSON pointer or byte offset) and **what kind** it is, never the value. This is the automated proof, for an audit, that a template is secret-free.

### 5.8 Instantiate on the target

1. Lint the template (§5.7). If it came in a package, decrypt, check every chunk and verify the `templateId` first (§6.1, §6.4).
2. Check `template.json` `minEdgeVersion` ≤ the target Edge's version. Opening a profile in an older Edge can corrupt it, so refuse unless `--force`.
3. **Let Edge initialise natively.**
   1. Create the empty instance folder `~/.edgeai/profiles/<name>` (or `EDGEAI_PROFILES_DIR`).
   2. Start Edge on it once with `--no-first-run` and the policies.
   3. Wait for its first window, then close it through CDP.

   Edge now owns a target-native `Local State`, encryption key, `Preferences` and `Secure Preferences`, all created by Edge on the target.
4. **Merge** the template into the instance:
   - add the allow-listed `Local State` fields, never replacing Edge's;
   - merge `Preferences` key by key, template keys winning;
   - copy `Bookmarks`, `Custom Dictionary.txt` and, with the layers, `History`/`Favicons`/`Top Sites`/`Shortcuts`/`Collections` and packed extensions;
   - apply `names.json`.
5. Register the profile in `profiles.json` with `kind`, the template id, and a **relative** `UserDataDir`.
6. Start it. Late-bound settings are applied (§5.9), extensions are installed from `extensions.json`, and with `tabs.json` the tabs open after sign-in.
7. `edgeai profile doctor <name>`: close, reopen, and diff `Preferences` before and after. Every setting Edge reset is named with the reason, so a non-portable setting shows up as a finding, not a mystery.
8. Write an audit line (§10.3).

### 5.9 Late binding: nothing environment-specific is stored

Anything that depends on where the profile runs is supplied **at launch** and never stored in the template:

| Setting | Bound by |
|---|---|
| user-data-dir | `ProfilesDir()` + relative name, resolved before launch |
| download folder | `DownloadDirectory` policy, or `download.default_directory` written into the instance at start, from `EDGEAI_DOWNLOADS_DIR` |
| cache, crash dumps | `--disk-cache-dir`, `--crash-dumps-dir` → temp (also keeps instances small) |
| language, time zone | `--lang`, `--accept-lang`, `TZ` from env |
| proxy | env / policy, never `Preferences` |
| unpacked extensions | `--load-extension=<path on this machine>` |
| policies | registry (Windows) or `/etc/opt/edge/policies/managed` (Linux) from `policies.json` + node values |
| display | `DISPLAY` from Xvfb, or headless |

### 5.10 Version compatibility

- `template.json` records `sourceEdgeVersion` and `minEdgeVersion` (the major version of the source).
- Older target: refused (§5.8).
- Newer target: fine; Edge migrates `Preferences` and `History` forward.
- The `Preferences` allow-list is per schema version of edgeai. Unknown keys from a newer Edge are dropped, not guessed.

---

## 6. Package format: `.edgeprofile`

A package is a template in one file. Stdlib only, like the rest of edgeai: `archive/tar`, `compress/gzip`, `crypto/aes`, `crypto/cipher`, `crypto/sha256`, `crypto/hmac`.

### 6.1 Envelope

```
+--------------------------------------------------------------+
| magic        "EDGEAIPKG\x00" (10 bytes)                      |
| version      uint16 = 1                                      |
| header len   uint32                                          |
| header       JSON, NOT encrypted, no personal data           |
|   { "format":1, "templateId":"sha256:…",                     |
|     "cipher":"aes-256-gcm-stream"|"none",                    |
|     "kdf":"raw"|"pbkdf2-sha256", "kdfParams":{...},          |
|     "keyId":"<label>", "chunk":65536,                        |
|     "noncePrefix":"<base64 7 bytes>",                        |
|     "created":"RFC3339", "tool":"edgeai x.y.z" }             |
| body         canonical tar.gz of the template, chunked AEAD  |
+--------------------------------------------------------------+
```

- **A package is always secret-free.** It is built from a template, never from a `local-clone`; `export` and `pack` refuse a machine-bound local clone (extract a template first). A package never contains cookies, passwords, site storage or `os_crypt`.
- **Why encrypt a secret-free package at all?** Bookmarks, settings and history are still **confidential company data**: internal hostnames, report names, project names. Encryption is **on by default**. `cipher:"none"` is allowed only for a `base`-only package, and only after the lint gate passed.
- **Streaming AEAD**:
  - 64 KiB chunks;
  - nonce = 7-byte random prefix ‖ 4-byte counter ‖ last-chunk flag;
  - the header is the additional data of chunk 0;
  - this detects tampering, truncation and reordering.
- **Keys**:
  - `--key-file` (Kubernetes Secret, or a CSI secrets-store volume backed by the company KMS / Key Vault);
  - `--key-env`;
  - `--passphrase-env` (PBKDF2-HMAC-SHA256, ≥ 600k iterations; stdlib `crypto/pbkdf2` on Go 1.24+).

  Because the package carries no credentials, losing a key means losing bookmarks and settings, not sign-ins.

### 6.2 Tar layout

The template tree of §5.2, plus `checksums.sha256` for `profile verify`.

### 6.3 `template.json`

```json
{
  "schema": 1,
  "name": "ops-reporting",
  "kind": "clone",                        // clone | managed
  "templateId": "sha256:…",
  "parent": "sha256:… (previous template, after a commit)",
  "sequence": 7,                         // per profile; an import refuses an older one
  "base": "sha256:… (delta base, if this is a delta export)",
  "signer": "sha256:… (Ed25519 public key, if signed)",
  "layers": ["base", "history"],
  "source": { "os": "windows", "arch": "amd64", "edgeChannel": "stable",
              "edgeVersion": "143.0.3650.66", "profileFolder": "<source folder name>" },
  "minEdgeVersion": 143,
  "prefsAllowList": 3,                    // version of the allow-list used
  "scrubbed": { "bookmarks": 2, "tabs": 0 },   // counts only
  "extensions": 4,
  "created": "2026-12-19T10:00:00Z",
  "createdBy": "edgeai 0.x.y",
  "lint": { "passed": true, "rules": 6 }
}
```

It holds no email addresses, account names, machine names or paths. Every field is safe to show in a ticket.

A **delta** export (`--delta <base>`) stores only members that differ from the base. Import needs that base template in the local store, applies the delta, and then verifies the resulting `templateId`, so a delta can never produce a template other than the one it claims.

### 6.4 Hardening the package pipeline

The envelope protects the contents; these protect the machine that opens them.

- **Authenticity, not only confidentiality.** AEAD with a shared key proves that *a* key holder made
  the package, not *which*. `export --sign-key` adds an Ed25519 signature over the header and the
  body hash; public keys are pinned in `~/.edgeai/trusted-keys/`. `node` refuses unsigned packages
  unless `--allow-unsigned`, and the audit line records the signer.
- **No rollback.** `template.json` carries `sequence` (per profile) and `parent`. A node remembers
  the last imported sequence and refuses an older package (`--force-rollback`, audited).
- **The header is untrusted.** Strict JSON with unknown fields rejected, a bounded `chunk`, bounded
  KDF parameters, and `cipher:"none"` only for `base` (§6.1).
- **Extraction is hostile input.** `unpack` rejects absolute paths, `..`, drive letters, symlinks,
  hard links and non-regular members; it enforces a member count, per-file and total size limits
  (zip bomb), and a path length limit; it writes into a fresh staging dir with files `0600` and dirs
  `0700`, never following a link. Only after validation is the tree merged into the instance.
- **Template identity is checked.** After unpack, the canonical tar hash must equal the `templateId`
  in the header and in `template.json`, so a package cannot claim to be another template.
- **Key hygiene.** A key file with a group/world-readable mode or a broad Windows ACL is refused.
  Keys are read once, never put on the command line, and redacted from logs. `rekey` writes a new
  random nonce prefix; reusing a key with the same prefix is a hard error.
- **Audit chain.** Each `audit.log` line includes the hash of the previous line, so deletion or
  editing is detectable (§10.3).

---

## 7. CLI, MCP, API and managed profiles

### 7.1 CLI

```text
edgeai profile create <name> [--start]             managed: empty template + instance, policies applied
edgeai profile extract <edge-profile-folder> --as <name> [--with-history] [--with-tabs] [--with-extension-files]
                                                   template from a local Edge profile (read-only on the source)
edgeai profile-open clone --profile "<folder>" --text <name> --yes
                                                   same machine + same OS user: exact full copy (local-clone, secrets kept,
                                                   never exported); any other target: extract secret-free template + instantiate
edgeai profile commit <instance> [--as <name>]     re-extract a template from an instance (§5.6; refuses local-clone)
edgeai profile export <name> -o <file.edgeprofile> [--key-file F | --key-env V | --passphrase-env V] [--sign-key F] [--delta <base>]
                                                   template only; refuses a machine-bound local-clone
edgeai profile import <file> [--name N] [--replace] [--start] [--force] [--allow-unsigned] [--force-rollback]
                                                   = verify + instantiate (§5.8)
edgeai profile inspect <file|name>                 header, template.json, layer sizes, lint summary
edgeai profile verify <file>                       decrypt + checksums + lint, writes nothing
edgeai profile lint <file|name>                    §5.7
edgeai profile doctor <name>                       §5.8 step 7
edgeai profile diff <a> <b>                        per-file hash diff of two templates/packages
edgeai profile rekey <file> --key-file OLD --new-key-file NEW
edgeai profile adopt <user-data-dir> --as <name>    normalise an existing folder into an instance + template (no secrets copied)
edgeai profile snapshot <name> -o <file> [--key-file F] [--sign-key F]
                                                   opaque instance snapshot, node failover only (§4.5)
edgeai profile restore <file> [--name N]            same crypto domain only (§4.5)
edgeai profile rm <name> [--yes]                   closes its Edge (own close), deletes instance (and template with --all)

edgeai node [--listen ADDR] [--profile NAME ...] [--source URL] [--xvfb]
```

`Start-EdgeClone.ps1` becomes a thin wrapper over `edgeai profile-open clone`, so the copy logic lives in one place: on the same machine and OS user it does the exact full mirror; for any other target it uses the secret-free template path.

### 7.2 MCP

- `edge_profiles` and `edge_open_profile` list and open `managed` / `imported` profiles too. `edge_open_profile mode=managed confirm=true` may create an empty managed profile.
- Export, import, commit and remove stay **CLI only**. They write files outside the browser and are a human decision.
- No MCP tool reads cookies or storage for export. (None exists today; this plan adds none.)

### 7.3 Remote access for a node

- **MCP over HTTP** (Streamable HTTP, `/mcp`) next to stdio, sharing the tool table in [server.go](../internal/mcp/server.go).
- **Orchestrator API** on a non-loopback `--listen` requires:
  - a bearer token from `EDGEAI_TOKEN_FILE` (optionally mTLS);
  - a Host allow-list (`EDGEAI_ALLOWED_HOSTS`).

  Plain HTTP off loopback is refused unless `--insecure-http` is set behind an mTLS mesh, with a documented risk acceptance.

  Tokens are compared in constant time, read from a file with restrictive permissions, never accepted in a query string, and never logged.
- **CDP is never exposed**: `--remote-debugging-address=127.0.0.1` inside the container.
- The portal and WebDriver get the same listen and auth options.

### 7.4 Policies for managed and node profiles

Linux reads `/etc/opt/edge/policies/managed/*.json`; on Windows edgeai uses per-profile preferences and never writes the machine registry. Verify each name against the deployed Edge version.

```json
{
  "SyncDisabled": true,
  "PasswordManagerEnabled": false,
  "AutofillCreditCardEnabled": false,
  "AutofillAddressEnabled": false,
  "HideFirstRunExperience": true,
  "DefaultBrowserSettingEnabled": false,
  "MetricsReportingEnabled": false,
  "PromptForDownloadLocation": false,
  "DownloadDirectory": "${EDGEAI_DOWNLOADS_DIR}",
  "BrowserAddPersonEnabled": false,
  "BrowserGuestModeEnabled": false,
  "ExtensionInstallForcelist": ["<from extensions.json>"],
  "ExtensionInstallBlocklist": ["*"],
  "URLAllowlist": ["<from node values>"],
  "URLBlocklist": ["*"]
}
```

With the password manager and autofill off, an instance never even stores a password or card. `URLAllowlist`/`URLBlocklist` limit a node to the apps it is for.

### 7.5 Launch flags by platform

Refactor `startClone` into `launch.go` plus `launch_windows.go` / `launch_linux.go` / `launch_darwin.go`:

| Flag | Windows | Linux node | Why |
|---|---|---|---|
| `--user-data-dir` (resolved absolute), `--profile-directory=Default` | ✓ | ✓ | canonical layout |
| `--remote-debugging-port=N`, `--remote-debugging-address=127.0.0.1`, `--remote-allow-origins=*` | ✓ | ✓ | CDP loopback only |
| `--no-first-run --no-default-browser-check` | ✓ | ✓ | |
| backgrounding / occlusion flags | ✓ | ✓ | Teams keeps rendering |
| `--disk-cache-dir`, `--crash-dumps-dir` → temp | ✓ | ✓ | instance stays small |
| `--disable-sync` | managed | ✓ | no account sync state |
| `--lang`, `--accept-lang`, `TZ` | opt | env | late binding |
| `--load-extension` | unpacked only | same | no paths stored |
| `--password-store=basic` | – | ✓ | the container has no keyring daemon; the instance's own cookies stay on its volume except for an approved node→node snapshot (§4.5, §10.1) |
| `--disable-dev-shm-usage` | – | when `/dev/shm` < 1 GiB | |
| `--headless` | opt | opt | default is headful under Xvfb |
| `--disable-gpu` | – | under Xvfb | |
| `--no-sandbox` | never | only with `EDGEAI_NO_SANDBOX=1` and a written exception | |

Other changes:

- `edgeExe` honours `EDGEAI_EDGE_PATH` and the Linux paths (`/opt/microsoft/msedge/msedge`, `/usr/bin/microsoft-edge-stable`).
- `portFromProcesses` reads `/proc/*/cmdline` on Linux.
- The `robocopy` mirror is kept **only** for a same-machine, same-OS-user local exact clone (§4.3, Revision 4); every other clone uses the allow-list extractor and instantiate (§5).

---

## 8. Container and Kubernetes

### 8.1 Image (`deploy/docker/Dockerfile`, sketch)

```dockerfile
FROM debian:bookworm-slim
ARG EDGE_VERSION=stable
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl gnupg tini xvfb \
      fonts-liberation fonts-noto-core fonts-noto-cjk fonts-noto-color-emoji \
    && curl -fsSL https://packages.microsoft.com/keys/microsoft.asc | gpg --dearmor -o /usr/share/keyrings/microsoft.gpg \
    && echo "deb [arch=amd64 signed-by=/usr/share/keyrings/microsoft.gpg] https://packages.microsoft.com/repos/edge stable main" \
         > /etc/apt/sources.list.d/microsoft-edge.list \
    && apt-get update && apt-get install -y --no-install-recommends microsoft-edge-${EDGE_VERSION} \
    && rm -rf /var/lib/apt/lists/*
COPY deploy/policies/managed.json /etc/opt/edge/policies/managed/edgeai.json
COPY bin/edgeai-linux-amd64 /usr/local/bin/edgeai
RUN useradd -u 10001 -m -d /home/edge edge && mkdir -p /data && chown edge:edge /data
USER 10001
ENV EDGEAI_STATE_DIR=/data/state EDGEAI_PROFILES_DIR=/data/profiles EDGEAI_DOWNLOADS_DIR=/data/downloads EDGEAI_XVFB=1
ENTRYPOINT ["/usr/bin/tini","--","edgeai","node"]
```

- Pin the Edge version per image tag (`edgeai-node:<edgeai>-edge<major>`). §5.10 then compares against a known version.
- Fonts for Vietnamese diacritics, CJK and emoji.
- **Licensing:** legal to confirm that Edge may be put into an internal image. The fallback is a Chromium image; templates are browser-neutral apart from Edge-only preference keys, which are dropped on Chromium.
- Signed, scanned, internal registry only.

### 8.2 `edgeai node` lifecycle

1. Read config: profile names, `EDGEAI_PROFILE_SOURCE` (`file:///…`, later `s3://` / `azblob://`, or `none` = managed), key file, listen address, token file.
2. If `/data/profiles/<name>` has no instance:
   - with a source: verify and instantiate (§5.8);
   - without one: create a managed profile.
3. With `EDGEAI_XVFB=1`, start Xvfb (`:99`, 1920x1080x24, `-nolisten tcp`) and set `DISPLAY`.
4. Single-process orchestrator (`--nodes 1`, no spawn, no promotion); Kubernetes restarts the container.
5. Open the profiles. Readiness requires them up; with `EDGEAI_READY_REQUIRES_SIGNIN=1`, also signed in.
6. Serve API, MCP over HTTP, WebDriver and the portal with authentication.
7. On SIGTERM:
   1. drain;
   2. finish or cancel jobs;
   3. call `Browser.close` and wait, so the instance's own data flushes to its own volume;
   4. optionally commit a template (§5.6; secret-free by construction);
   5. stop Xvfb and exit.

### 8.3 Kubernetes resources (`deploy/helm/edgeai-node`)

- **One StatefulSet per profile, `replicas: 1`.** A profile can be open in only one browser.
- **Volumes:**
  - PVC (RWO) at `/data` holds the instance, so sign-ins survive restarts;
  - `emptyDir` (Memory, 1 GiB) at `/dev/shm`;
  - `emptyDir` at `/tmp`;
  - a Secret / CSI secrets-store for the package key and API token.
- **Security context:**
  - non-root 10001;
  - `readOnlyRootFilesystem`;
  - no privilege escalation, all capabilities dropped;
  - seccomp profile that allows the Chromium sandbox.
- **Resources:** start at 1 CPU / 2 GiB requests, 2 CPU / 4 GiB limits, then tune from Phase 0.
- **Probes and shutdown:** `/health` (liveness), `/health?ready=1` (readiness), `terminationGracePeriodSeconds: 90`.
- **Service:** `ClusterIP` only. Access through the hub, an authenticated internal ingress, or `kubectl port-forward`.
- **NetworkPolicy:** ingress from the hub or approved namespaces only; egress to DNS, the egress proxy and the allowed SaaS domains.
- **Observability:** JSON logs to stdout; `/metrics` with requests, errors, queue, sign-in state per profile, Edge restarts, memory.

### 8.4 Running anywhere else

The same `edgeai node` runs in Docker or Podman, under systemd on a VM, or on Windows (no Xvfb, scheduled with `Register-EdgeAISessionTask.ps1`).

### 8.5 Signing in a node

1. **Remote view in the portal** (new, preferred).
   - The portal streams the tab with `Page.startScreencast` and sends input back with `Input.dispatch*`.
   - A human signs in, MFA included, the normal way. edgeai never sees or stores the credentials: they are typed into the page.
   - Off by default (`EDGEAI_REMOTE_VIEW=1`), its own single-use short-lived code bound to one tab and one operator, rate-limited, origin- and CSRF-checked, every session audited, no `eval`; it closes when the tab closes or the code expires.
2. **noVNC sidecar** on Xvfb: a fallback only, because it is a second remote-control surface to secure.

A session that ends shows `SIGN-IN NEEDED` in `/health` and in a metric, so an operator gets alerted and signs in again through remote view. Sign-ins are never copied in from another machine.

### 8.6 Moving or rebuilding a node

- **Restart, reschedule, drain:** same PVC, same instance, no copy.
- **New node, new cluster, PVC lost:** instantiate the latest committed template, then sign in again. If a storage snapshot or `profile snapshot` exists and the crypto domain matches, restore it instead (§4.5).
- **Templates are stored** in object storage under `templates/<name>/<templateId>.edgeprofile`, encrypted client-side. Templates are content-addressed, so repeated commits with no change cost nothing. Keep the last N.

---

## 9. Hub and many nodes (later phase)

- **Hub**: a Deployment with no browser. It keeps a node registry and per-profile leases (one owner per profile).
- **Registration**: nodes with `EDGEAI_HUB_URL` and a node token register (`POST /nodes`) and heartbeat.
- **Routing**: the hub takes the existing `RunRequest` format ([orchestrator.go](../internal/hub/orchestrator.go)) and forwards it to the node that holds the profile; WebDriver is routed by `edgeai:profile`. The CLI and MCP clients do not change.
- **Templates**: the hub can list templates and their ids, and show which template each node's instance came from. It never handles instance data.
- **Placement**: static (one StatefulSet per profile). Dynamic placement through an operator is out of scope until needed.

---

## 10. Security and compliance

### 10.1 Threats and controls

| Threat | Control |
|---|---|
| edgeai copies or moves a secret to another machine/user/OS/container/node, or into a template/package | Allow-list extraction (§4.2), lint gate on extract, commit and instantiate (§5.7), no CDP export of cookies or storage, no secret layers in the format. CI test: extract a fixture profile seeded with fake cookies, passwords, storage tokens and `os_crypt`, and assert none of them appears in the template. |
| A local exact clone's secrets leave the machine | Local clone is allowed only on the same machine and same OS user (DPAPI domain check; target path on another share/user refused); marked `local-clone` / machine-bound in `profiles.json`; `export`, package, `commit`, `snapshot` and node source refuse it; extracting a template from it still runs the secret-free extractor and lint. Covered by CI test: local exact clone keeps fake secrets/sign-ins, export of it is refused, extracted template passes the secret canary test. |
| A secret hides in an allowed file (a token in a bookmark URL, in history, in a preference) | URL scrub (§5.3), `history` opt-in and refused on matches, `Preferences` key allow-list, lint scans of content |
| A template reveals the source user or machine | generated `Local State`, no account keys, identity lint (emails, SIDs, user/machine names, home paths) |
| A package is leaked | Encrypted by default (it holds confidential company data, not credentials). Keys in KMS / Key Vault. Stored only in approved storage. |
| Instance data on a node (its own cookies, `--password-store=basic`) | Stays on its PVC by default. It may move only as an opaque signed snapshot between nodes of the same crypto domain, with approval (§4.5). PVC encrypted at rest. Non-root, read-only root, restricted service account, no `kubectl exec` without approval. Dedicated accounts only. |
| Node API used by someone else | Token or mTLS, Host allow-list, NetworkPolicy, ClusterIP only, CDP loopback inside the pod |
| AI agent misuse | No MCP export, import or commit. `edge_evaluate` off on nodes. URL allow-list policy. |
| Customer data / PII | Dedicated accounts per purpose, URL allow-list, no customer PII or financial systems without explicit approval |
| Bypassing org security | Out of scope by rule (§1). Where policy blocks a node, that answer is final. |
| Supply chain | Pinned Edge, signed and scanned images, edgeai dependency-free |

### 10.2 Approvals

- IT security: dedicated accounts for nodes, sign-in from the cluster, remote view (Phase 3–4). The local exact clone (same machine, same OS user) preserves today's behaviour and needs no further approval; IT security confirms it stays machine-bound and is never exported.
- Security: review of the `Preferences` allow-list and the lint rules (Phase 1), and of the `history` layer (Phase 2). The instance-snapshot path (§4.5) needs its own written approval: it is the only way an instance's own data leaves its volume (a local exact clone never leaves its machine).
- Legal: Edge in a container image (Phase 3).
- Platform: namespace, egress proxy, Key Vault / KMS, storage (Phase 3–5).

### 10.3 Audit trail

Every local exact clone, extract, commit, export, import, instantiate, rekey and remove, every remote-view session and every template download writes one JSON line to `~/.edgeai/audit.log` (stdout on a node). Each line holds:

- time, action, profile, template id, layers;
- lint result and rule count, scrub counts;
- for a local exact clone: source folder, target folder, same-machine/same-user check result, `machine-bound: true`;
- OS user / pod, edgeai version, result.

It never holds URLs, values or account names. The template id ties each audit line to an exact, reproducible template.

---

## 11. Implementation phases

Sizes: S ≈ days, M ≈ 1–2 weeks, L ≈ 2–4 weeks for one engineer.

### Phase 0: spike and decisions (S)

- Edge for Linux in a container under Xvfb and headless; sign in to Teams, Outlook, Power BI and Slack with a **test** account; measure CPU and memory.
- Confirm on the deployed Edge versions:
  - which `Preferences` keys survive instantiate (feeds the allow-list);
  - that a generated `Local State` without `os_crypt` gives a clean first start;
  - the policy names in §7.4.
- IT: may the intended accounts sign in from the cluster egress IPs?
- Exit: findings appended here; decisions on §12.

### Phase 1: local exact clone, secret-free portable clone and cross-platform launcher (M)

- **Compliance fix first, scoped to portable copies:** split `copyProfile` and `Start-EdgeClone.ps1` by target:
  - **same machine and same OS user:** keep the exact full mirror (`robocopy /MIR`, caches skipped) and register the clone as `kind: local-clone`, `machine-bound: true`; secrets and sign-ins stay, nothing is stripped. Refuse targets on another machine/share or user.
  - **any other machine/user/OS/container/node:** use the allow-list extractor and instantiate; the clone stops carrying cookies, passwords, storage and `os_crypt`.
  - **Existing clones:** flag them by kind in `edgeai profiles`: a same-machine/same-user full copy becomes a valid `local-clone` (never exportable); anything else is "legacy full copy" and is not portable. Never export any of them. `edgeai profile rebuild <name>` can optionally convert a full copy to a secret-free portable clone; the user signs in once.
- `internal/profile/`: `extract.go`, `allowlist.go`, `sanitize.go` (Preferences, Bookmarks, URL scrub), `localstate.go` (generator), `canon.go`, `names.go`, `lint.go`, `instantiate.go`, `doctor.go`; local clone helper + crypto-domain/same-machine check in `internal/hub/clone.go` / `profiles.go`.
- `launch.go` per OS, `EDGEAI_EDGE_PATH`, Linux `/proc` discovery, late binding (§5.9), relative registry paths with migration.
- `edgeai profile create | extract | lint | doctor | rebuild | adopt`, `edge_open_profile mode=managed`; `export | commit | snapshot` refuse `local-clone`.
- Tests, all with fake fixture profiles:
  - **local exact clone test:** same-machine clone contains the fake cookies, passwords, storage tokens, `os_crypt` (and sign-ins still work with a fake DPAPI fixture), is marked machine-bound, and is refused by `export`, `commit`, `snapshot` and node source;
  - **secret canary test** on the portable/template path (fake cookies, passwords, storage tokens, `os_crypt`, a JWT in a bookmark, an email and a home path in `Preferences`), asserting none of them reaches the template or any package;
  - allow-list completeness: an unknown file is excluded;
  - deterministic output: two extracts give the same template id;
  - name mapping;
  - an instantiate + doctor run on Windows and Linux in CI.
- Exit: `edgeai profile-open clone …` on the same machine and user gives an exact clone that keeps sign-ins; for any other target it gives a working clone with bookmarks and settings and no secret files, and the same template starts on Linux.

### Phase 2: packages, commit, history (M)

- `pack.go`, `unpack.go`, `crypt.go` (stream AEAD), `hardening.go` (signature, sequence, safe unpack), `commit.go`, `diff.go`, `audit.go`.
- `history`, `tabs` and `extension-files` layers with their lint rules.
- Commands `export | import | inspect | verify | commit | diff | rekey | rm`.
- Tests:
  - round trip;
  - tampered, truncated, wrong key;
  - an archive with `..`, an absolute path, a symlink or a zip bomb is refused;
  - an unsigned package is refused by a node, an older `sequence` is refused, a `templateId` mismatch is refused;
  - `cipher:none` only for `base`;
  - downgrade refused;
  - commit of an unchanged instance gives the same template id;
  - a history file containing a fake SAS URL is refused.
- Exit: template Windows → Linux → Windows round trip with `profile diff` showing only documented changes.

### Phase 3: `edgeai node` and container (M)

- Single-process mode, `--listen`, token/mTLS, Host allow-list, SIGTERM drain, `/health?ready`, `/metrics`, JSON logs, MCP over HTTP.
- `profile snapshot` / `profile restore` (§4.5), and the restore path for a storage-level `VolumeSnapshot` (lock-file cleanup, relative paths, `doctor`).
- Dockerfile, policy file, CI image build, sign and scan (push gated by the release approval).
- Exit: `docker run` a node from a package, sign in, and run Teams/Outlook read commands from a laptop over the authenticated API.

### Phase 4: Kubernetes and remote sign-in (M)

- Helm chart, NetworkPolicy, seccomp, probes; portal remote view; sign-in metric and alert.
- Exit: in staging, a node starts from a template, is signed in through remote view, survives restarts and drains, and alerts on session end.

### Phase 5: template storage and hub (L, as needed)

- Object storage for templates, retention, KMS envelope keys, per-profile `Lease`; hub registration, routing and portal.
- Exit: `edgeai --use <profile> …` from a laptop runs on a cluster node through the hub, and a lost PVC is rebuilt from the latest template plus one sign-in.

### Files expected to change

| Path | Change |
|---|---|
| `internal/hub/clone.go` | robocopy mirror kept for same-machine/same-user exact clone only; other targets use the extractor; launch split into `launch*.go`; extraction moves to `internal/profile` |
| `scripts/Start-EdgeClone.ps1` | thin wrapper over `edgeai profile-open clone` (no own copy; exact on same machine/user, secret-free otherwise) |
| `internal/hub/profiles.go` | `Spec.Kind` (`local-clone`, `clone`, …), template id, relative paths, machine-bound flag, legacy-clone flag, registry migration; crypto-domain check |
| `internal/hub/orchestrator.go` | listen/auth, Host allow-list, single-process mode, drain |
| `internal/hub/portal.go` (+ html) | remote view, listen/auth |
| `internal/hub/webdriver.go` | listen/auth |
| `internal/cdp/discover.go` | `EDGEAI_EDGE_PATH` |
| `internal/mcp/server.go` (+ `http.go`) | HTTP transport; managed profiles |
| `internal/profile/` (new) | extract, allow-list, sanitise, canonicalise, lint, instantiate, doctor, commit, pack, crypt, hardening, adopt, snapshot, audit (all secret-free; local exact clone helper stays in `internal/hub`) |
| `cmd/edgeai/main.go` | `profile …` and `node` commands |
| `deploy/` (new) | Dockerfile, policies, Helm chart |
| `.github/workflows/release.yml` | image build, sign, scan |
| `README.md` | local clone on same machine/user is an exact copy (keeps sign-ins, never exported); clones for other targets/templates/packages are secret-free (sign in once); nodes |
| `go.mod` | Go 1.24 for `crypto/pbkdf2` |

---

## 12. Decisions needed

| # | Question | Options | Recommendation |
|---|---|---|---|
| 1 | Existing full-copy clones (they hold DPAPI-encrypted secrets copied before this change) | keep as local exact clone / rebuild to secret-free / delete | keep them as `local-clone` when on the same machine and OS user (Revision 4: exact clone keeps sign-ins); mark machine-bound, refuse export/commit/snapshot; offer optional `profile rebuild` to a secret-free portable clone; any cross-machine copy is legacy and not portable |
| 2 | `history` layer | never / opt-in with lint refusal / opt-in with a SQLite library for row scrubbing | opt-in with lint refusal; revisit the library later |
| 3 | Identities on nodes | personal / dedicated | dedicated, IT-approved |
| 4 | Headful or headless | Xvfb / headless | Xvfb by default |
| 5 | Edge or Chromium image | Edge / Chromium / both | Edge if legal approves |
| 6 | Package key management | Secret / KMS envelope | Secret (KMS-backed) first |
| 7 | Remote access | port-forward / ingress + mTLS / hub | port-forward first, hub later |
| 8 | Sandbox | seccomp + userns / `--no-sandbox` | sandbox on |
| 9 | Go version | 1.22 / 1.24 | 1.24 |
| 10 | Instance snapshot for failover | never / storage snapshot only / storage or `profile snapshot` | storage snapshot first, `profile snapshot` when there is none; approval required (§4.5) |
| 11 | Package authenticity | optional signature / mandatory for nodes | mandatory for nodes, optional on a laptop |
| 12 | `adopt` of a foreign folder | never / normalise without secrets | normalise: extract a template, instantiate locally, sign in |

---

## 13. Risks

| Risk | Impact | Mitigation |
|---|---|---|
| Tenant policy refuses sign-in from containers | work accounts cannot run on nodes | Phase 0 check with IT; dedicated accounts; accepted as final if refused |
| Users expect clones to keep sign-ins | same-machine/same-user clone keeps them (exact copy); other targets need one sign-in | documented: local clone exact, portable clone secret-free; one sign-in per portable instance, then it persists |
| The `Preferences` allow-list misses a wanted setting | a setting does not travel | `doctor` names it; add a reviewed line to the allow-list |
| A new Edge version adds a secret store | none copied into templates/packages: not on the allow-list; local exact clone copies the whole profile by design but stays on the machine | allow-list design; secret canary test in CI; machine-bound flag and export refusal for `local-clone` |
| A local exact clone folder is copied or synced elsewhere (share, backup, another user) | DPAPI-bound secrets cannot be decrypted by another user/machine; if copied within same user+machine via share, still same domain | refuse target path on another machine/share or user; mark `machine-bound`; docs warn not to copy the folder off the machine; audit and CI test |
| Token-like strings in history | history layer refused | user clears those entries, or keeps `base` only |
| Microsoft web apps differ headless or on Linux | commands fail on nodes | Xvfb by default; run the command test set on a node in CI |
| Edge licence for images | cannot ship the image | legal check in Phase 0; Chromium fallback |
| Memory use of heavy apps | OOM kills | one or two profiles per pod; limits from Phase 0 |
