# Vela for macOS

Vela targets macOS 14.0 or later. Each build contains one architecture.
Build on an Intel Mac for x86_64 or on Apple silicon with native arm64 Go tools
for arm64. Only the Intel package has been built and inspected here. Apple
silicon and OS releases other than macOS 14.8.1 remain unverified.

## Install and open

1. Obtain the disk image from a source you trust. This build has an ad hoc
   signature, no Developer ID and no Apple notarization. The signature does
   not establish who published it.
2. Open `Vela.dmg`, drag Vela to Applications, wait for the copy to finish and
   eject the image. Quit any earlier copy before replacing it.
3. Open Vela from Applications in Finder. If macOS cannot verify the developer,
   first check the source of the download. If you trust it, go to **System
   Settings → Privacy & Security**, choose **Open Anyway** for Vela and confirm
   the prompt. Stop if macOS reports malware or a damaged app. See
   [Apple’s opening guidance](https://support.apple.com/en-us/102445).
4. Check for Workflows, the Mochi icon with the version after the Vela name in
   the sidebar, and the desktop connection status at the foot of the sidebar. In
   Agents, select trusted local CLI executables if Vela does not find them.
   Install and authenticate the CLIs separately.

## What Vela runs at start

Finder and the Dock give an app only the system `PATH`, which does not reach
tools such as `node`, `pnpm` or a CLI installed with them. When every `PATH`
entry is `/usr/bin`, `/bin`, `/usr/sbin`, `/sbin` or `/usr/local/bin`, or `PATH`
is empty, Vela runs your shell (`$SHELL`, or `/bin/zsh`) once as an interactive
login shell. Your shell startup files run. Vela takes `PATH` and nothing else.

The window opens at once. Looking up and starting programs waits for the shell,
for at most 10 seconds plus process cleanup. If the shell fails or takes longer,
Vela keeps its `PATH` and logs one line. A start from a terminal whose `PATH`
has any other folder runs no shell. After you install a tool into a new folder,
quit Vela and open it again.

## Permissions and removal

Use a disposable folder for the first project. Vela runs as your user.
macOS may ask for access to protected folders or for notification permission.
Grant only the access needed for your workspace. Notifications are optional; a notification for a waiting agent question names the step without including the question text.
Review commands and agent permissions before starting a workflow. Commands
can modify files, and agents can send prompts to external services. When you
approve a push from the change review page, Git pushes the reviewed branch to
the remote repository you chose; nothing is pushed without your approval.

To uninstall, finish or cancel active runs, quit Vela, move Vela.app to the
Trash and discard the downloaded disk image. This leaves projects, exported
files, agent installations, credentials and Vela history in place.

[Desktop startup](../cmd/desktop/main.go) uses Go's `os.UserConfigDir()` and
the literal directory `Vela`. On macOS the database is
`~/Library/Application Support/Vela/vela.db`. Logs, artifacts and run worktrees
(`~/Library/Application Support/Vela/worktrees`) and Antigravity sessions
(`~/Library/Application Support/Vela/agy`) share that Vela directory.
Neither the bundle identifier `dev.vela.app` nor the name or
location of the copied bundle selects this path, so existing user data does not
need to be moved. System preferences, permission grants and WebKit caches may be
associated with the bundle identifier separately.

Version 3.0.0 updated the database to number 17, which 4.0.0 keeps, and
v2.0.0 and earlier refuse to open it afterwards. If you may want to return, quit
Vela and copy that Vela directory before you install a new version.

For a full history reset, quit every copy and back up that Vela directory
before moving it to the Trash. This removes local settings, profiles, workflow
definitions, history, stored outputs, agent questions with their answers
(redacted as in logs), session IDs recorded on attempts, saved
commit identities, and recorded publication history (author name and email,
commit message, branch, and remote address), including data shared with
development builds. When a workflow uses session continuity, Claude Code and Codex keep
the session transcript in their own storage under their own rules; resetting Vela
does not delete those. Sessions of Antigravity are in the Vela directory. Do not delete the project directory.

## Build

Use the [project prerequisites](../README.md) and Xcode Command Line Tools.
From the repository root run the following.

```sh
pnpm --dir frontend install --frozen-lockfile
./build/package-macos.sh
```

The [script](../build/package-macos.sh) embeds the production frontend, builds
the Go desktop executable and packages the [Mochi PNG](../build/appicon.png)
as a multi-resolution ICNS. [version.txt](../build/version.txt) feeds both
bundle version fields and the in-app version. The script signs locally and
checks the bundle before creating a compressed disk image with an Applications
link. Outputs are ignored under `build/out/Vela.app` and `build/out/Vela.dmg`.
Use `--app-only` to skip disk image creation. This leaves any older DMG untouched.

## M7.4 verification

No clean macOS machine was available. On macOS 14.8.1 (23J30), Intel x86_64,
from base `6f5ce2a`, the app-only build passed. The bundle contained
`Contents/MacOS/Vela`, `Contents/Resources/Vela.icns`, `Contents/Info.plist`
and the code signature. The plist reported version 1.0.0, identifier
`dev.vela.app` and minimum OS 14.0. The icon decoded to ten standard and
Retina PNGs, 16 through 1024 pixels. Plist lint and strict signature verification
passed both before and after copying the app directly to a temporary directory
with spaces and Vietnamese characters.

A later full build from `65a66de` on the same Mac created `Vela.dmg`. The image
opened in Finder with `Vela.app` and the Applications link, and the app launched
from the mounted image with the user's existing, empty data. The sidebar showed
the Mochi mark expanded and collapsed, the status bar showed `Vela 1.0.0`, and
the image ejected after quitting. No permission or Gatekeeper prompt appeared
for this locally built image.

Still open: a clean Mac, a downloaded (quarantined) image, installing into
Applications, uninstall and Apple silicon.

On a permitted Mac, run the full build, then check the mounted copy in a
disposable account. The shell check below launches the copied executable with
a fresh home and signals only its own child. Verify the UI before pressing Return.

```sh
(
  set -e
  trial=$(mktemp -d "${TMPDIR:?}/Vela kiểm tra.XXXXXX")
  mkdir "$trial/Home"
  hdiutil attach -readonly -nobrowse -mountpoint "$trial/Image" build/out/Vela.dmg
  trap 'hdiutil detach "$trial/Image"' EXIT
  test "$(readlink "$trial/Image/Applications")" = /Applications
  ditto "$trial/Image/Vela.app" "$trial/Vela.app"
  plutil -lint "$trial/Vela.app/Contents/Info.plist"
  codesign --verify --strict "$trial/Vela.app"
  env HOME="$trial/Home" CFFIXED_USER_HOME="$trial/Home" \
    "$trial/Vela.app/Contents/MacOS/Vela" &
  child=$!
  read -r answer
  kill -TERM "$child"
  wait "$child" || true
  test -s "$trial/Home/Library/Application Support/Vela/vela.db"
)
```

On a clean Mac, also repeat the Finder install from a downloaded image.
Check folder selection, both CLI paths, notifications, a disposable command,
cancellation, relaunch and removal. Confirm the data directory survives app
removal. Record OS, architecture and any security prompts before acceptance.
