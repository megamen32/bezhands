# GPTAdmin Approval for macOS (prototype v0.1.1)

Rust owns the request, exact argv, execution and receipt. AppKit and LocalAuthentication ask the active console administrator for Touch ID or their Mac password. No extra root daemon, network listener, NOPASSWD sudoers rules or password storage.

## System Client and approval mode

1. Install the system Client: `sudo bash install-client.sh --hub https://YOUR-SERVER`. It downloads the pinned BezHands Client release archive for Apple Silicon or Intel, stops if its SHA-256 differs from the pinned value, installs `/Library/PrivilegedHelperTools/com.bezhands.client` and the LaunchDaemon `com.bezhands.client`, and prints the device fingerprint. The Server owner approves the device by that fingerprint. Ordinary commands run as the user who called sudo.
2. Install the protected Approval copy: `./install.sh --system`.

The protected CLI accepts `--mode`, `--set-mode manual|automatic` and `--request --reason TEXT -- /absolute/program [args...]`.

- **Manual** is the default: no mode file means manual. Every root command waits for Touch ID or the administrator password on this Mac.
- **Automatic** skips the prompt only for owner requests through the system Client: the Server checks a direct full owner connection (no profile, no delegate, no file rules, current revision) and marks the job; the Client then calls `--owner-request`. Everything else, including CLI `--request`, still asks.
- **Changing the mode** in either direction needs a root caller of the protected copy and a fresh local authentication. Without it nothing is written.

The MCP tool `macos_approval` on the system Client accepts `{"action":"status"}`, `{"action":"set_mode","mode":"automatic"}` or `{"action":"run","reason":"Verify administrator access","argv":["/usr/bin/id","-u"]}`. While the protected copy is installed and the Client runs as root, explicit root `shell_exec` commands are refused: use `macos_approval run`. File tools and other privileged services keep their own authorization.

### Live check on a test Mac (not done yet)

Neither the installer nor the mode has run on a real Mac. Use a spare Mac with an administrator account and Touch ID, not a working machine:

1. `sudo bash install-client.sh --hub https://TEST-SERVER`; approve the printed fingerprint on the test Server; `sudo launchctl print system/com.bezhands.client` shows it running.
2. Edit one hex digit of `CLIENT_SHA256_arm64` (or `_x64`) in a copy of the script and run it on a clean Mac: it must stop with `SHA-256 ... nothing installed`, and `/Library/LaunchDaemons/com.bezhands.client.plist` must not exist.
3. `./install.sh --system`; `sudo /Library/PrivilegedHelperTools/com.bezrabotnyi.gptadmin-approval.app/Contents/MacOS/gptadmin-approve --mode` prints `manual`.
4. From a direct owner connection: `macos_approval` `{"action":"run","reason":"check","argv":["/usr/bin/id","-u"]}` shows the prompt on the Mac; cancel gives no command, approve returns `0`.
5. `{"action":"set_mode","mode":"automatic"}`: the Mac asks; cancel leaves `manual`, approve sets `automatic`. Repeat step 4: no prompt, returns `0`.
6. The same run from a profile-scoped or read-only connection is refused by the Server; `sudo gptadmin-approve --request ...` on the Mac still asks in automatic mode.
7. `{"action":"set_mode","mode":"manual"}` asks again and restores the prompt.

## Build and install from the GPTAdmin repository

From the repository root, run `cd extras/os/macos/approval && ./install.sh` as the active macOS user (requires Xcode CLT and Rust). No root changes are made by this script. The application is an optional companion and is not included in the unified Node binary.

For a source-only check, run `cargo test --locked --offline` from this directory. The macOS release build uses native AppKit and LocalAuthentication and requires a macOS build host. The biometric test in the menu does not execute a privileged command.

Preview without executing:

```sh
~/.local/bin/gptadmin-approve --preview --reason 'Restart GPTAdmin ShellMCP' -- /bin/launchctl kickstart -k system/com.gptadmin.shellmcp
```

Request from an SSH session belonging to the active console user:

```sh
~/.local/bin/gptadmin-approve --request --reason 'Test administrator access' -- /usr/bin/id -u
```

The user-only CLI needs Apple Touch ID for sudo enabled in `/etc/pam.d/sudo_local` (`auth sufficient pam_tid.so`) and may request a second Touch ID because the OS grants root separately. The system Client does not need this PAM setup. No change to sudo PAM is performed automatically.

## Existing root callers (optional protected system install)

Root invocation is intentionally refused from a user-writable app bundle. An administrator may install a reviewed, signed bundle under `/Library/PrivilegedHelperTools/com.bezrabotnyi.gptadmin-approval.app` with root:wheel ownership and no group/world write permissions on every ancestor. Call that bundle's executable with `--request --reason ... -- /absolute/program ...`. This mode presents the GUI in the active console user's session via launchctl asuser and sudo -u, then runs the held argv as root only after the child returns successful approval. This is an application-level approval guard for an already-authorized root caller, not an OS-wide security boundary or a replacement for sudo.

No new command listener or privileged escalation service is installed. Other GPTAdmin root paths are not intercepted. The root-mode prompt can expire or be rejected. Once execution begins, cancellation/timeout is not guaranteed to undo command effects. Indirect scripts can perform additional actions beyond their argv; never pass secrets as command-line arguments. Only the exact argv is displayed, not an audit of every side effect. Production use requires local integration, positive and negative Touch ID tests and review of the trusted installation path.

## Menu bar

Open GPTAdmin Approval.app to keep a shield/lock icon in the macOS menu bar. The menu includes a biometric-only test and Quit. No root action is performed by the test. The status UI is independent of request processes and does not intercept other GPTAdmin root operations. This release adds no login item automatically.
