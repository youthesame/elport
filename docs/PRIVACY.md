# Privacy Policy

Applies to `elport` `v0.2.8` and later.

`elport` collects no telemetry, tracks no usage analytics, and performs no automatic update checks. The developers receive no user data.

## Data sent

- **eLabFTW server**: Document bodies, metadata, comments, and Attachments are sent only to the HTTPS origin of your configured `base_url`. Cross-origin redirects are refused.
- **Updates**: `elport self-update` contacts GitHub Releases only when you explicitly run it.
- **MCP**: `elport mcp` returns read-only eLabFTW content over local stdio to the connected MCP client. Whether that client forwards content to an external AI provider depends on the client's own settings.

## Data stored locally

- **API keys**: Stored in Windows Credential Manager on Windows, Keychain on macOS, and Secret Service on Linux. On Windows and macOS, login fails without saving the API key to disk in plaintext if the OS credential store is unavailable, and credential resolution never falls back to `config.toml`. Only Linux builds fall back to `~/.config/elport/config.toml` (unencrypted, mode `0600`) with a warning when Secret Service storage fails.
- **Configuration**: Non-secret settings such as `base_url` are stored in `~/.config/elport/config.toml` and project `.elport.toml` files.
- **Sync state**: The last-synced Document body and metadata are stored unencrypted in `~/.config/elport/state/` for conflict detection.
- **Local files**: Working copy Documents, Attachments, Snapshots, and temporary conflict-merge files (such as `.base.md` and `.remote.md`) are stored in your working directories.

## Retention and deletion

- `elport logout <profile>` deletes the locally stored API key for that profile, including any `api_key` left in `config.toml` by older versions. To revoke an API key on the server, use the eLabFTW Web UI.
- Uninstalling the binary does not delete local files automatically. Delete `~/.config/elport/` to remove configuration and sync state, and delete your working directories to remove local files.
- `elport` never deletes remote Entities or Attachments. Server-side retention follows your eLabFTW server administrator's policy.
