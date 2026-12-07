# چیدمان سرور (محل فایل‌ها)

همه‌چیز در یک چیدمان تمیز و قابل پیش‌بینی زندگی می‌کند. هر وقت بخواهی از
**Manage → File Locations** در CLI هم می‌توانی همین را ببینی.

| مسیر | چیست |
|------|------|
| `/root/SamanTun` | بستهٔ نصب و آرشیوهای دانلودشده. |
| `/root/SamanTun/backups` | فایل‌های `.tar.gz` [بکاپ](backup-restore.md). |
| `/etc/samantun` | کانفیگ تونل‌ها (هر تونل یک `.toml`) و وضعیت اجرا. |
| `/usr/local/bin/samantun` | خودِ باینری. |
| `samantun-<name>.service` | یک unit سیستمد به‌ازای هر تونل. |
| `samantun-monitor.service` | [سرویس مانیتور](monitor-service.md). |

مسیر نصب در `/etc/samantun/install_path` ثبت می‌شود؛ همان چیزی که
 uninstaller می‌خواند تا بداند چه چیزی را پاک کند.

---
[← بازگشت به README اصلی](../README.md)
