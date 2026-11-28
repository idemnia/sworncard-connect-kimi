---
name: sworncard-setup
description: Connect SwornCard in a local Windows or macOS Kimi Code session when the user says «Подключи SwornCard», or update the personal connection after PAT rotation. The user enters their PAT in a separate masked system dialog.
---

Use this skill on an explicit setup or rotation request. Launch the helper from the directory containing this installed skill. Use an absolute path. The helper takes no arguments and opens the password field itself.

- On native Windows, run `scripts/SwornCardKimiSetup.exe` and wait for exit. In PowerShell, use `Start-Process -FilePath $helper -Wait -PassThru` with the absolute executable path and report its exit code.
- On macOS, execute `/usr/bin/ruby --disable-gems /absolute/path/to/scripts/setup-macos.rb`.
- An SSH, WSL, container, web-only or remote workspace needs a local Kimi Code session on the user's Windows desktop or Mac to display the window.

Let the user paste the PAT into the helper's window. Keep it out of chat, tool arguments, logs and clipboard reads. Do not read or display personal MCP settings, reconstruct the token or send it to another service. The fixed endpoint shown in the window is `https://connect.sworncard.ru/mcp`.

Exit 0 means the personal configuration was saved. Exit 1 means the user cancelled. On any other result show the helper's public error and stop. Saving settings does not establish that a service is available.

After saving, ask the user to open a new Kimi Code chat and send **«Проверь подключение и покажи, какие сервисы доступны через SwornCard.»** In English, “Check the connection and show which services are available through SwornCard.”

For that request, use the selected SwornCard server's live catalogue and passport status. If several personal connections exist and the intended one is unclear, ask which one to use. Describe the services returned by the catalogue. If the connection has no passport and the user did not name a service, or the named service is absent from a successful catalogue result, follow the server's advertised passport-only setup in this turn. For an admitted service explicitly requested by the user, follow its service setup. A catalogue error leaves service availability unknown.

Show the enrollment link and expiry returned by the server. Ask the user to finish in their browser, return to the same chat and repeat the discovery request above (or their original request for a known service). Use only the link returned for that setup. If the server cannot supply passport-only setup, say so. Never select a default service or execute a business operation to obtain a link.
