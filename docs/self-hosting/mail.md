# Mail

Mail is optional. Without it Afloat works in full and shows no mail option anywhere. With it, Afloat can send [alerts](#alerts) about Backups and [Backups by mail](#backups-by-mail). It never mails Invitations or password resets.

## Turn it on

You need an SMTP relay that offers **STARTTLS**, usually on port 587, and a password that is good only for sending. Port 465 is not supported. In `.env`:

| Variable | |
|---|---|
| `AFLOAT_SMTP_HOST` | The relay's host name. Setting it turns mail on. |
| `AFLOAT_SMTP_PORT` | Required with the host, for example `587`. |
| `AFLOAT_EMAIL_FROM_ADDRESS` | Required with the host: `afloat@example.com` or `Afloat <afloat@example.com>`. |
| `AFLOAT_SMTP_USERNAME`, `AFLOAT_SMTP_PASSWORD` | Optional. Without a username the app does not sign in to the relay. |
| `AFLOAT_MAIL_MAX_ATTACHMENT_MB` | Default `20`. The largest attachment, in megabytes of 1,048,576 bytes. |
| `AFLOAT_MAIL_SEND_NOW_GAP_MINUTES` | Default `10`. Minutes after a Backup is mailed to a Member, a scheduled mail included, before **Send a Backup now** mails them again. `0` removes the limit: any Member with the password can then send as often as they ask. |

Then `docker compose up -d`. The app's log has a line `"msg":"mail","enabled":true`. A missing port or sender stops the app starting, and the log names the variable.

**Who can receive mail:** a Member can type any address as their own, so think about who your Members are before you turn mail on.

## Alerts

Short mails about Backups, in each Member's language. They carry no attachment, no link and nothing about spending.

- **A Restore was done, or undone.** Goes to every Member, always.
- **Off-site storage has been failing for 24 hours**, and a second one when it works again. Goes to Members who left **Backup alerts** on, which is the default.

## Backups by mail

A Member can have the newest Backup mailed to them daily or weekly, when it has changed, or send one with **Send a Backup now**. The Household needs a Backup passphrase first. The attached `.age` file is **always encrypted** with it, and the passphrase is never in the mail.

- **The passphrase is the whole defence.** The file stays in the relay's and the mailbox's storage, where Afloat cannot delete it. Use a long, random passphrase; 12 characters is only the least the app accepts.
- **To open one,** use **Restore from a file** on the Backups page, or [open it without Afloat](backups.md#open-an-encrypted-backup-without-afloat).
- **Size:** a Backup over the limit is not attached, and the mail says so. An attachment grows by about a third on the way, so set the limit well under your relay's own.

## When a mail does not arrive

Look for a short code in `docker compose logs app`; the full reason is in the relay's own log.

| Code | Usual cause |
|---|---|
| `dial` | The relay cannot be reached: wrong host or port, or a firewall. |
| `timeout` | Port 465, a slow relay, or a file too large for your uplink. A send is given up after 30 seconds without progress, or 5 minutes in all. |
| `starttls` | The TLS handshake or the certificate failed. Afloat never falls back to clear text. |
| `auth` | Wrong username or password, or a relay without TLS: Afloat does not send a password in clear text. |
| `rcpt` | The relay refused the recipient. |

A scheduled Backup that failed is tried again every hour, and the Member sees the last failure in Settings. Off-site alerts are tried again; Restore alerts are not. A relay that takes more than 30 seconds to confirm may deliver a mail that Afloat counts as failed, so the same Backup can arrive more than once.
