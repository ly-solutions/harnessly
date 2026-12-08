# Install Harnessly for Mac

Download the `harnessly-macos-arm64` artifact from a successful
[native-cef run](https://github.com/ly-solutions/harnessly/actions/workflows/native-cef.yml).
Unzip the artifact, open `Harnessly-macOS-arm64.dmg`, then drag Harnessly to Applications.

This build uses an ad hoc signature and requires Apple Silicon and macOS 14 or later.
In Applications, Control-click Harnessly and choose **Open**. If macOS blocks
the launch, open **System Settings → Privacy & Security** and select
**Open Anyway** for Harnessly. See [Apple's instructions](https://support.apple.com/en-us/102445).

Paste your hub's URL and approve the sign-in in your browser. The workspace
screen offers access to Files, Computer use and Browser individually. The hub
must support desktop discovery and sign-in. Enable the `hub-devices` switch for
your account on the hub to pair the Mac and use the local tools. You can
open the workspace with any or all of these turned off.

To connect another hub, click the workspace icon at the upper left and choose
**Добавить пространство…**. You can also use **Файл → Добавить пространство…**
or press **Shift–Command–N**. Paste the new hub's address and sign in through
your browser. The workspace menu shows the connected hubs and their shortcuts
from **Command–1** through **Command–9**. Choose **Настройки пространства…**
in that menu to manage access for the current workspace.

In the chat's tools, open **Agent browser** and choose **On this Mac**. Use
**Browser → Return Control to Agent** after taking over the local page.

To receive chat alerts with the window closed, turn on notifications for the
workspace in the Harnessly Agent menu and allow alerts in macOS when asked.
