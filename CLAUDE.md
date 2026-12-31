# VC — Volkov Commander Clone

Dual-pane terminal file manager written in Go + tview/tcell, classic DOS blue theme.

- Repo: `github.com/feherk/vc` (public)
- Module: `github.com/feherkaroly/vc`

## Key Files

- `main.go` — entry point, version string, flag parsing
- `internal/app/app.go` — main App struct, file ops, dialogs, menu, config save/load
- `internal/app/update.go` — built-in self-update from GitHub releases
- `internal/app/run.go` — Enter on a file: `runCommand` decides script/executable vs. open-with-default-app; `OpenOrRun` runs it under `TviewApp.Suspend` (SIGINT caught, "Press Enter to return")
- `internal/app/keybindings.go` — all keyboard shortcuts + mouse handlers
- `internal/config/config.go` — Config struct (panels + servers), Load/Save to `~/.config/vc/config.json`
- `internal/menu/items.go` — MenuDefs struct, menu item builders
- `internal/menu/dropdown.go` — custom Dropdown widget (use this, NOT tview.List for menus)
- `internal/menu/menubar.go` — MenuBar widget with mouse click support
- `internal/dialog/server.go` — server list dialog (F1, uses tview.Table NOT List)
- `internal/vfs/sftpfs.go` — built-in SFTP client (x/crypto/ssh); `internal/vfs/sshcmd.go` — SFTP over the system `ssh -s sftp` (security keys, passphrases, ssh-config)
- `internal/dialog/format.go` — format selection dialog (custom formatBox widget)
- `internal/dialog/chmod.go` — chmod/chown dialog (custom chmodBox widget, formatBox pattern)
- `internal/dialog/chmod_unix.go` — Unix: file ownership, ACL read/write via getfacl/setfacl
- `internal/dialog/chmod_other.go` — non-Unix stubs
- `internal/dialog/quickpaths.go` — Quick Paths dialog
- `internal/dialog/password.go` — password dialog with optional confirm mode
- `internal/fnbar/fnbar.go` — function key bar at bottom, clickable
- `internal/panel/render.go` — panel rendering (Brief/Full modes)
- `internal/theme/theme.go` — all color definitions

## Build & Release

- `./build.sh` — builds all release assets into `dist/` (`CGO_ENABLED=0`, `-trimpath`, version read from `main.go`); `--local` = linux only, `--install` = replace `~/.local/bin/vc` (keeps `vc.bak`, `--rollback` restores), `--no-notarize` = sign but skip Apple
- Release assets: darwin arm64 + linux amd64 + windows amd64 (3 files). No Intel Mac build.
- macOS binary is **Developer ID signed + notarized** by `build.sh` via `rcodesign` (works on Linux, no Mac needed): keys in `~/.secrets/apple/` (`developerid.pem`, `notary-key.json`), identifier `hu.feherkaroly.vc`, hardened runtime. Without signing Gatekeeper prompts on every new build downloaded by a browser.
- Release: bump `Version` in `main.go` → `./build.sh` → commit → push → `gh release create vX.Y.Z dist/vc-* -R feherk/vc`
- Version in `main.go` var, NOT ldflags (build.sh passes the same value via ldflags)

## Important Patterns & Lessons

### tview/tcell Gotchas

- **`tview.List` has broken background colors** — always prefer `tview.Table` or custom widgets
- **`tview.Table` inside dialog overlays doesn't render cells with `EnableMouse(true)`** — use custom Draw widgets (formatBox, Dropdown) that render directly to screen
- **Custom dialog widgets must NOT call `DrawForSubclass()`** — that fills the full-screen overlay with black. Only draw the dialog box area directly.
- **Table doesn't handle `MouseLeftDoubleClick`/`MouseRightClick`** → `consumed=false` → tview skips `draw()`. Fix: `go QueueUpdateDraw(func(){})` after every custom mouse action handler
- **tview generates `MouseLeftDoubleClick` INSTEAD of `MouseLeftClick` for the 2nd click** (not both) — need dual detection: native + custom 800ms backup
- **`SetRoot(pages, true)` triggers focus cascade** → must save/restore `activePanel` around it in `Run()`

### Mouse Support (v2.6.0)

- `EnableMouse(true)` in `New()` — activates tcell mouse reporting
- Left click: positions cursor (tview Table handles natively via `SetSelectable`)
- Double-click: `MouseLeftDoubleClick` + custom 800ms backup on `MouseLeftClick` → calls `p.Enter()`
- Right-click: `MouseRightClick` → `ToggleSelectionAt(idx)` from mouse Y position
- FnBar: `OnClick func(fn int)` + `MouseHandler()` — X slot calculation from click position
- MenuBar: `OnClick func(idx int)` + `MouseHandler()` — X position to menu item index
- Dropdown: `MouseHandler()` — click item to execute action, click outside returns not-consumed
- App-level `SetMouseCapture` dismisses menu on click outside (checks MenuBar y==0 and dropdown rect)
- `activeDropdown *menu.Dropdown` in App — tracks current dropdown for hit-testing
- FnBar/MenuBar OnClick handlers need `go QueueUpdateDraw(func(){})` to ensure dialogs are redrawn

### Application Logic

- `SaveConfig()` must preserve servers — calls `config.Load()` first then `saveConfigWithServers()`
- Menu dropdowns use custom `menu.Dropdown` widget, NOT `tview.List`
- Server dialog uses `tview.Table` NOT `tview.List`
- `CmdLineFocused` flag must be reset on: Tab (switchPanel), Backspace on empty input, Escape
- Panel focus tracking (`SetFocusFunc`) must ignore changes during `MenuActive`/`ModalOpen`
- F2 format dialog: context-dependent (encrypt for files + archives, decrypt for .enc, extract for archives, compress for dirs/multi). Encrypt/decrypt go through the VFS (`encryptFile`/`decryptFile` take a `vfs.FileSystem`), so they work on SFTP panels too; compress/extract are local-only (`showRemoteError`). Decrypt never overwrites (`uniqueFileName`) and strips any path from the stored name; extract tolerates `./` root entries and falls back to 0644 for zero-mode files; archive writers return Close errors (disk full).
- `runWithSpinner()` reusable helper for async ops with spinner
- Config stores `active_panel` (0=left, 1=right), restored on startup
- Quick Paths: config `QuickPaths map[string]string`, Alt+1..9 keybindings
- Recursive `showDialog` pattern (ServerDialog & QuickPathsDialog) for dialogs that reopen after sub-actions
- SFTP via system ssh (`vfs.UsesSystemSSH`): used when `SystemSSH` is set, when neither key nor password is given, or when `ssh.ParsePrivateKey` fails on the key (sk-/YubiKey keys, passphrase-protected keys). Runs `ssh -s -- host sftp` (prefers `/opt/homebrew/bin/ssh` on macOS — Apple's ssh has no FIDO support), `sftp.NewClientPipe` on its pipes. `connectPanel` wraps it in `TviewApp.Suspend` so PIN/touch prompts reach the terminal; SIGINT is caught so Ctrl+C only kills ssh. Key Path: bare name → `~/.ssh/<name>`, `~/` expanded (`vfs.ExpandKeyPath`). `SFTPFS.Close` closes the sftp client, then waits/kills the ssh process. `Via` (server field "Via host"): `ssh [-i key] -- via 'ssh -o BatchMode=yes -s [-p] [-l] -- host sftp'` — the relay's own keys authenticate the second hop (`sshArgs`, `shellQuote`); forces system ssh. With a terminal on stderr ssh writes there directly (security-key "Confirm user presence" notice; a pipe makes ssh exec a missing ssh-askpass) and logs via `-E <tempfile>`, whose last line is the error text; the file is removed on failure and in `SFTPFS.Close`.
- Several keys per server (v3.6.0): Key Path may be a comma/semicolon separated list (`id_yk, id_yk_utazo` — one sk key file per YubiKey; `vfs.SplitKeyPaths`). `connectPanel` then shows the key picker (`dialog.ShowKeyDialog`, page `keypick`, the generalized `formatBox`: arrows + Enter, `1`..`9`, Esc cancels) and connects with a copy of the server config whose `KeyPath` is the chosen key, so everything below (`UsesSystemSSH`, `sshArgs`, Via hop) sees a single key. No picker when the server is already connected. `finishConnect` stores the key of every successful single-key SFTP connection in config `last_key`; the picker preselects it (`vfs.KeyIndex`, compared as expanded paths). Why a picker and not `ssh -i a -i b`: with verify-required sk keys OpenSSH asks for the PIN before it can tell that the plugged-in YubiKey is not the one of the key file (single device → selected blindly), so the wrong order costs a wasted PIN round. If a list ever reaches the vfs layer unpicked, all keys are passed on (`-i` each / one signer each).
- Enter on a file → `OpenOrRun` (v3.5.0): Unix `.sh/.bash/.command` → bash (or directly when exec bit set), `.zsh` → zsh, exec bit + no/script extension (`.py/.pl/.rb/.run/.bin`) → direct; exec bit with other extension (exFAT/SMB 0777) is NOT run. Windows `.bat/.cmd/.exe/.com` via `cmd /c`, `.ps1` via powershell. Anything else → `OpenFile` (open/xdg-open/start). Unit test `run_test.go`.
- Self-update: Commands → Check for Updates, GitHub API (`feherk/vc/releases/latest`), asset pattern `vc-{GOOS}-{GOARCH}`, atomic binary replace via temp file + `os.Rename`
- Symlink: File menu → Symlink, creates symlinks in inactive panel dir pointing to active panel entries. Single entry → input dialog for link name, multiple → original names. Local-only (`os.Symlink`), no spinner needed.
- File attributes: File menu → Attribútum (hotkey A), chmod/chown dialog with custom chmodBox widget. VFS Chmod/Chown on LocalFS, SFTPFS (supported), FTPFS (error). Owner/group picker via Enter on input field, searchable list from `/etc/passwd`/`/etc/group`. Default ACL section for directories on Linux when `getfacl`/`setfacl` installed (`sudo apt install acl`). Multi-file: applies same settings to all selected entries. Build tags: `chmod_unix.go` (unix) / `chmod_other.go` (!unix).

### File Type Color Coding

- `fileColor()` in `render.go` — colors by extension after dir/executable checks
- Archives (.zip, .tar, .gz, etc.) → `ColorArchive` (dark red)
- Documents (.pdf, .doc, .xls, etc.) → `ColorDocument` (magenta)
- Media (.jpg, .mp3, .mp4, etc.) → `ColorMedia` (bright purple)
- Source/config (.go, .json, .yaml, etc.) → `ColorSource` (bright cyan)
- Encrypted (.enc) → `ColorEncrypted` (bright red)
- Symlinks → `ColorSymlink` (light blue-white), `@` prefix in name
- Color constants defined in `theme.go`

### Symlink Display

- `@` prefix before symlink names in both Full and Brief modes
- `ColorSymlink` (light blue-white) for symlink entries in `fileColor()`
- Footer shows `@ → /path/to/target` when cursor is on a symlink (instead of summary)
- `HandleSelectionChanged()` calls `UpdateTitle()` to refresh footer on cursor move
- Listed in README Features section

### File Attributes (Chmod/Chown)

- Custom `chmodBox` widget based on `formatBox` pattern (direct `screen.SetContent`, no `DrawForSubclass`)
- ALL key handling in `Box.SetInputCapture` (not `InputHandler`) — tview routing quirk with Pages
- Sections: Tulaj/Csoport/Egyeb perm bits → Special bits (SetUID/SetGID/Sticky) → Owner input → Group input → [ACL] → Buttons
- Tab navigates sections, Left/Right within section, Space toggles bit, r/w/x keys toggle specific bit
- Special bits: `[x] SetUID  [ ] SetGID  [ ] Sticky` checkboxes, Space toggles
- Octal display: shows `2775` (4-digit) when special bits set, `775` (3-digit) when not
- Owner/Group: Enter opens searchable list picker overlay, typing filters, Up/Down navigates
- `getfacl` must be called WITHOUT `-d` flag — with `-d` the output omits `default:` prefix but parser expects it
- VFS interface: `Chmod(path, mode)` and `Chown(path, uid, gid)` on LocalFS/SFTPFS/FTPFS
- **Special bits must use Go `os.ModeSetuid`/`os.ModeSetgid`/`os.ModeSticky` flags** (bits 28/27/26), NOT Unix octal values (04000/02000/01000 = bits 11/10/9). `os.Chmod` converts via `syscallMode()` internally.
- **Linux kernel silently clears setuid/setgid/sticky** if user lacks CAP_FSETID and file's group is not in user's groups — `chmod` returns 0 (no error!) but bit is not set. Post-chmod stat() verification detects this and shows warning.
- `ListUsers()`/`ListGroups()` parse `/etc/passwd`/`/etc/group` (unix build tag)

### Encryption

- AES-256-GCM + Argon2id
- File format: `[uint16 name len][name][salt][nonce][ciphertext+tag]`
- Filename header (length + name) is passed as AAD to `gcm.Seal`/`gcm.Open` — tampering with the stored filename is detected during decryption
- Argon2id params: time=1, memory=64MB, threads=4, keyLen=32

## User Preferences

- Language: Hungarian communication
- Workflow: build all platforms → commit → push → create/update GitHub release
- Prefers compact dialogs, clean theme, no unnecessary info shown
