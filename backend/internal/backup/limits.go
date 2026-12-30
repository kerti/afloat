// Package backup is where a Household's Backup lives in code
// (docs/adr/go/0007-backups.md). Today it holds only the numbers the maintainer
// ruled on 18 Dec 2026 (#321, O2); the writer, the reader, the scheduler and the
// Restore arrive with their slices and grow it.
//
// Each var is one so that a test can lower it, as a cap too large to commit a
// fixture for is otherwise untestable: a test sets one and puts it back, and
// nothing in production assigns to any of them. The transfer limits are read when a
// request arrives, never copied at start-up, so a lowered one is seen by a
// server already built. contract/openapi.yaml's info.x-afloat-backup-limits
// states the same numbers and a test in internal/httpserver fails when they
// differ from these; the same test checks that the operations that bind a limit
// name it in their text.
package backup

import "time"

var (
	// UploadMaxBytes caps a request body that carries a Backup, and an off-site
	// object read as one (the ciphertext, and what it decrypts to). 32 MiB, the
	// whole multipart body, framing included.
	UploadMaxBytes int64 = 32 << 20

	// UploadReadDeadline is how long an upload's body may take to arrive. It
	// replaces AFLOAT_HTTP_READ_TIMEOUT on that route alone.
	UploadReadDeadline = 5 * time.Minute

	// DownloadWriteDeadline is how long a download's answer may take to be
	// written. It replaces AFLOAT_HTTP_WRITE_TIMEOUT on that route alone.
	DownloadWriteDeadline = 5 * time.Minute

	// TransferHandlerBound is how long the handler of a transfer route may run,
	// the press apart (PressHandlerBound): a deadline and a minute to work in.
	// It replaces the handler Timeout (AFLOAT_HTTP_WRITE_TIMEOUT) on those
	// routes alone. The Restore and its undo are among them: the password check
	// and the pre-restore Backup run before RestoreDeadline starts, and the
	// whole request has to outlast both. It also bounds their work once it
	// outlives its client (outlivingTheClient).
	TransferHandlerBound = 6 * time.Minute

	// PressHandlerBound is how long the handler of Take a Backup now may wait for
	// its visit, as Uruni's press may (#433, ruled 28 Dec 2026). It replaces the
	// handler Timeout (AFLOAT_HTTP_WRITE_TIMEOUT) on that route alone. It bounds
	// the wait and never the visit, which has no deadline.
	PressHandlerBound = 15 * time.Minute

	// ExpandedMaxBytes is what a file may expand to, counted from the bytes
	// actually read and never from a header the file declares for itself.
	ExpandedMaxBytes int64 = 64 << 20

	// BackupFileMaxBytes is the most the writer will write: a Backup over it,
	// compressed, is not written (ruled 18 Dec 2026, after review), so the
	// writer makes no file an upload would refuse for its size. 32 MiB less
	// 64 KiB (ruled 19 Dec 2026): UploadMaxBytes counts the whole multipart
	// body, and the 64 KiB is room for the framing around the file.
	BackupFileMaxBytes int64 = 32<<20 - 64<<10

	// RowsMaxPerTable is the most rows a file may hold in one table. The writer
	// refuses to make a file over its own caps.
	RowsMaxPerTable = 200_000

	// StagingExpiry is how long a staged Backup waits for its Restore: one per
	// Member, a second inspect replacing it, and the file deleted when the time
	// is up.
	StagingExpiry = 10 * time.Minute

	// RestoreDeadline is the ceiling on a Restore's write transaction: past it
	// the Restore rolls back and asks to be retried, rather than hold up every
	// other request on the one connection for longer. The maintainer raised it
	// from 10 s to 60 s on 27 Dec 2026 (#402): a server slower than the one it
	// was measured on would refuse a very large Household at every try.
	// Changing it goes back to the maintainer.
	RestoreDeadline = 60 * time.Second
)

// removeRetry is how long after a staged file could not be deleted it is tried
// again.
const removeRetry = time.Minute

// The two numbers of #389 (ruled 26 Dec 2026). They are constants, and not in
// the contract's x-afloat-backup-limits: the operations' own text states them.
const (
	// MaxKeyGeneration is the highest key generation a destination may push N to
	// (K1): a save that lists and would choose a higher one is refused. It leaves
	// later changes of passphrase plenty of room below the nine digits
	// ParseObjectKey reads.
	MaxKeyGeneration = 1_000_000

	// passphraseListTimeout bounds the one listing a change of passphrase makes
	// (K2): past it the change goes on without it.
	passphraseListTimeout = 10 * time.Second
)
