# Test vectors for the age wrapper

All files below were made by the real `age` tool (v1.4.0, the same module
version `go.mod` pins), never by Uruni's own code. The passphrase for both is

    golden vector passphrase

and both hold the bytes of `golden.txt`.

| File | Work factor | What it is for |
|---|---|---|
| `golden-wf17.age` | 17 | The golden vector: Uruni must open it, and `age -d` must too. |
| `cli-default-wf18.age` | 18 | What a plain `age -p` makes. Uruni must refuse it with `ErrWorkFactor`. |

## How they were made

`age -p` reads its passphrase from the terminal (`/dev/tty`), so it cannot be
piped. Both files were produced by driving it through a pty with `expect`:

    spawn age -p -o OUT golden.txt
    expect "Enter passphrase*";  send "golden vector passphrase\r"
    expect "Confirm passphrase*"; send "golden vector passphrase\r"
    expect eof

**The command has no flag for the work factor**; it always uses 18. So:

- `cli-default-wf18.age` comes from the stock Homebrew `age` 1.4.0, unmodified.
- `golden-wf17.age` comes from `age` built from the very same v1.4.0 source
  (`filippo.io/age/cmd/age`, copied out of the module cache) with exactly one
  line changed in `cmd/age/age.go`, the hook that was left there for tests:

      var testOnlyConfigureScryptIdentity = func(r *age.ScryptRecipient) { r.SetWorkFactor(17) }

  Everything else, the header, the MAC, the stream, is that program's own code
  path. Only the work factor differs from a stock run.

To regenerate, repeat the above (the factor is the first `scrypt` stanza's last
argument, readable in the file's text header). The ciphertext differs on every
run (random file key and salt), so a regenerated file is a new vector and nothing
else in the repository depends on its bytes, only on what it decrypts to.
