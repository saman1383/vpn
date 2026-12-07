# Server layout (file locations)

Everything lives in a tidy, predictable layout. You can also see this any time
from **Manage → File Locations** in the CLI.

| Path | What |
|------|------|
| `/root/SamanTun` | The release bundle and downloaded archives. |
| `/root/SamanTun/backups` | [Backup](backup-restore.md) `.tar.gz` files. |
| `/etc/samantun` | Tunnel configs (one `.toml` per tunnel) and runtime state. |
| `/usr/local/bin/samantun` | The binary itself. |
| `samantun-<name>.service` | A systemd unit per tunnel. |
| `samantun-monitor.service` | The [monitor service](monitor-service.md). |

The install directory is recorded in `/etc/samantun/install_path`, which is what
the uninstaller reads to know what to remove.

---
[← Back to the main README](../README.md)
