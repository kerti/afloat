# Mail

Afloat sends mail only if you give it an SMTP relay. **With `AFLOAT_SMTP_HOST` unset, mail is off**: the app starts, sends nothing, and shows no mail option anywhere. There is no mail the app needs to work.

To turn it on, set these in `.env` (the compose file passes them to the app):

| Variable | |
|---|---|
| `AFLOAT_SMTP_HOST` | The relay's host name. Setting it is what turns mail on. |
| `AFLOAT_SMTP_PORT` | Required once the host is set: a whole number from 1 to 65535, for example `587`. |
| `AFLOAT_EMAIL_FROM_ADDRESS` | Required once the host is set: the address mail comes from, `afloat@example.com` or `Afloat <afloat@example.com>`. |
| `AFLOAT_SMTP_USERNAME`, `AFLOAT_SMTP_PASSWORD` | Optional. With a username the app signs in to the relay (AUTH PLAIN); without one it does not try. |
| `AFLOAT_MAIL_MAX_ATTACHMENT_MB` | Defaults to `20`. The largest attachment a mail may carry, in megabytes of 1,048,576 bytes. |
| `AFLOAT_MAIL_SEND_NOW_GAP_MINUTES` | Defaults to `10`. The least time, in whole minutes, since a Backup was last mailed to a Member before **Send a Backup now** mails them again. A scheduled mail counts too. |

**`AFLOAT_MAIL_SEND_NOW_GAP_MINUTES=0` turns the limit off.** Any Member who has the password can then send as often as they ask, through your relay, to any address they have typed as theirs. Leave it at `10` unless you want that.

The app starts the connection in the clear and switches to TLS (STARTTLS) whenever the relay offers it, checking the relay's certificate; if the relay offers TLS and the handshake fails, the mail is not sent, and the app never falls back to clear text. With a username set, a relay that does not offer TLS is refused: the password is never sent in clear text (except to `localhost`), and the send fails with the code `auth`. Only a relay with no username, such as Mailpit in development, is used in the clear. Use a relay that offers STARTTLS, usually on port 587 (or 25), and a password that is only good for sending. **Port 465 (TLS from the first byte) is not supported**: a relay on it waits for a TLS handshake that never comes, and the send fails with `timeout`.

**A host without a usable port or sender stops the app starting.** It logs one `fatal` line naming the variable (`AFLOAT_SMTP_PORT` or `AFLOAT_EMAIL_FROM_ADDRESS`) and exits; so does a limit that is not a whole number (`AFLOAT_MAIL_MAX_ATTACHMENT_MB` of 0 or less, a negative or non-numeric `AFLOAT_MAIL_SEND_NOW_GAP_MINUTES`), whether or not mail is on. `afloat reset-password` and `afloat restore` do not stop for it; `afloat restore` says so if it then cannot tell the Members (see [A Backup on a new server](restore.md#a-backup-on-a-new-server)).

**What the app logs about mail.** At boot, one line: `"msg":"mail","enabled":true` or `false`, and nothing about the host, the user, the sender or the password. A mail that fails to send is logged by a short code (`dial`, `timeout`, `starttls`, `auth`, `rcpt` and so on), never by the relay's own words, the recipient or a secret, and a failed mail never fails what the person was doing, except **Send a Backup now**, which says that it failed. There is no queue: a scheduled Backup by mail that did not go leaves the Member due, and each hourly pass tries again until one goes; a Member sees their last failure in Settings. The relay's own log is where the reason is.

### Alerts

With mail on, Afloat also sends short mails about the Backups themselves, to the account email of the Members of the Household concerned, in each one's language and time zone. They carry no attachment, no link and nothing about spending.

- **A Restore was done, or undone.** Every Member gets it, whatever their settings: it is how the others learn that the data was replaced. It says who did it, when, and which Backup was used.
- **Off-site storage has been failing for 24 hours**, and a second mail when it works again. Once for each run of failures, to the Members who left **Backup alerts** on (they are on until a Member turns them off). The server keeps when the failures began in `<data>/offsite/streak.json`, so a restart does not send the mail twice. If that file is damaged the app starts as usual, logs a warning and counts again from the next failure, which can cost one extra mail or one missing "it works again".

Alerts are sent once and are not queued. A failed one is logged by a short code; the off-site pair is tried again at a later hourly run while no Member's mail has gone, and a Restore one is not. Mail that is off sends nothing.

### Backups by mail

A Member can have the newest Backup mailed to their own address, daily or weekly (only when it has changed), or send one at once with **Send a Backup now**. It needs a Backup passphrase, and the Backup is **always encrypted** with it before it leaves the server: the attached file is named like an off-site object and ends in `.age`, and the passphrase is never in the mail.

- **Opening it.** **Restore from a file** on the Backups page takes the `.age` file and asks for the passphrase. Outside Afloat, on any machine with the `age` tool, `age -d -o household.json.gz <the file>` and the passphrase give a plain Backup.
- **A mailed copy is more exposed than one in off-site storage.** It stays in your relay's and the mailbox provider's storage for as long as they keep it, anyone who gets into that mailbox can take it away and try passphrases against it for as long as they like, and Afloat cannot delete it. **The passphrase is the whole defence**: 12 characters is the least the app accepts, so use a long, random one. A Member can have the relay send to any address they have typed as their own, so think about who your Members are before you turn mail on.
- **Size.** A Backup whose encrypted file is over `AFLOAT_MAIL_MAX_ATTACHMENT_MB` is not attached; the mail says so and gives its size. An attached file is about a third larger on the wire than on disk. **Set the limit under your relay's own**, allowing for that third: a relay that refuses the message makes it a failed send, not this notice. A send is given up when nothing has moved for 30 seconds, and after 5 minutes in all, so a large file on a slow uplink has up to 5 minutes; lower the limit if large sends still fail with `timeout`.
- **A slow relay can repeat a mail.** A relay that takes more than 30 seconds to answer after the whole message has gone to it (one that scans attachments, say) can deliver a mail Afloat counts as failed, so the same Backup may arrive again each hour.
- **Behind a reverse proxy.** **Send a Backup now** can take up to about five and a half minutes on a slow uplink, so a proxy with a shorter read timeout loses the answer although the mail still goes.
