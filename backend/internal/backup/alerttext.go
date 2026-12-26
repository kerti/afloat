package backup

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/kerti/afloat/backend/internal/email"
	"github.com/kerti/afloat/backend/internal/offsite"
)

// The words of the four Alerts (ADR 0009, *Alerts*), beside mailtext.go and by
// its rules. A subject holds catalog text only. A body holds, of what anyone
// typed, a Member's display name and nothing else, stripped by plainName; the
// layout escapes it in the HTML.

// alertSubjectPrefix starts every Alert's subject.
const alertSubjectPrefix = "Afloat: "

// alertSource is where the Backup of a Restore came from: its kind, when a name
// says it, or how it was handed over.
type alertSource string

const (
	// sourceUpload is a file a Member uploaded.
	sourceUpload alertSource = "upload"
	// sourceServerFile is `afloat restore`'s file.
	sourceServerFile alertSource = "server_file"
)

type alertCatalog struct {
	DoneHeading, Done     string
	UndoneHeading, Undone string
	// When and By take one value, Backup the instant and where it came from.
	When, By, Backup string
	// Operator is who, for `afloat restore`.
	Operator                                 string
	Sources                                  map[alertSource]string
	DoneAdvice, UndoneAdvice, OperatorAdvice string
	RestoreFooter                            string

	FailingHeading string
	// Failing takes the streak's start, Reason the category's words.
	Failing, Reason, Once string
	// ServerUnaffected is left out for CategoryOther, which a failure on this
	// server also is: a full Backup volume, say.
	ServerUnaffected, CheckSettings string
	RecoveredHeading                string
	// Recovered takes the instant.
	Recovered    string
	SwitchFooter string
	// Categories are the words of the screen's `offsite.category`, copied.
	Categories map[offsite.Category]string
}

var alertCatalogs = map[string]alertCatalog{
	"en-GB": {
		DoneHeading:   "Your Household was restored from a Backup",
		Done:          "Your Household's data in Afloat was replaced with a Backup.",
		UndoneHeading: "The last Restore was undone",
		Undone:        "Your Household's data in Afloat is back to how it was just before the last Restore.",
		When:          "When: %s",
		By:            "By: %s",
		Backup:        "Backup: %s, %s",
		Operator:      "the server's operator, at the command line",
		Sources: map[alertSource]string{
			alertSource(KindScheduled):  "scheduled",
			alertSource(KindManual):     "manual",
			alertSource(KindPreRestore): "from before a Restore",
			sourceUpload:                "an uploaded file",
			sourceServerFile:            "a file on the server",
		},
		DoneAdvice: "If nobody meant to do this, change your password and check your data. Until someone changes the " +
			"data, \"Undo last Restore\" on the Backups page brings back what was there before.",
		UndoneAdvice: "If nobody meant to do this, change your password and check your data. Until someone changes the " +
			"data, \"Undo last Restore\" on the Backups page takes this back.",
		OperatorAdvice: "If you didn't expect this, ask whoever runs the server.",
		RestoreFooter:  "Every Member gets this mail after a Restore, whatever their settings.",

		FailingHeading:   "Backups aren't reaching off-site storage",
		Failing:          "Since %s, Afloat hasn't been able to send your Household's Backups to off-site storage.",
		Reason:           "Reason: %s.",
		ServerUnaffected: "Backups on the server itself aren't affected.",
		CheckSettings:    "You can check the off-site settings on the Backups page.",
		Once:             "Afloat sends this once, and mails you again when it works.",
		RecoveredHeading: "Backups are reaching off-site storage again",
		Recovered:        "Your Household's Backups reached off-site storage again on %s. There is nothing you need to do.",
		SwitchFooter:     "You get this because Backup alerts are on for you. You can change that in Settings, under Mail.",
		Categories: map[offsite.Category]string{
			offsite.CategoryCannotConnect:  "couldn't connect; check the address",
			offsite.CategoryAddressRefused: "that address isn't allowed",
			offsite.CategoryUseHTTPS:       "the address must use https",
			offsite.CategoryAccessDenied:   "access was refused; check the access key and secret key",
			offsite.CategoryBucketMissing:  "no storage with that name was found",
			offsite.CategoryWrongRegion:    "the region doesn't match this storage",
			offsite.CategoryClockSkew:      "this server's clock doesn't match the storage provider's; ask whoever runs the server to check it",
			offsite.CategoryNotFound:       "the file wasn't found after it was sent",
			offsite.CategoryBadPassphrase:  "the file couldn't be opened with this passphrase",
			offsite.CategoryOther:          "something unexpected went wrong",
		},
	},
	"id-ID": {
		DoneHeading:   "Rumah tangga Anda dipulihkan dari cadangan",
		Done:          "Data rumah tangga Anda di Afloat diganti dengan isi sebuah cadangan.",
		UndoneHeading: "Pemulihan terakhir dibatalkan",
		Undone:        "Data rumah tangga Anda di Afloat kembali seperti tepat sebelum pemulihan terakhir.",
		When:          "Waktu: %s",
		By:            "Oleh: %s",
		Backup:        "Cadangan: %s, %s",
		Operator:      "pengelola server, lewat baris perintah",
		Sources: map[alertSource]string{
			alertSource(KindScheduled):  "terjadwal",
			alertSource(KindManual):     "manual",
			alertSource(KindPreRestore): "dari sebelum pemulihan",
			sourceUpload:                "berkas yang diunggah",
			sourceServerFile:            "berkas di server",
		},
		DoneAdvice: "Jika tidak ada yang bermaksud melakukannya, ganti kata sandi Anda dan periksa data Anda. Selama " +
			"belum ada yang mengubah data, \"Batalkan pemulihan terakhir\" di halaman Cadangan mengembalikan data sebelumnya.",
		UndoneAdvice: "Jika tidak ada yang bermaksud melakukannya, ganti kata sandi Anda dan periksa data Anda. Selama " +
			"belum ada yang mengubah data, \"Batalkan pemulihan terakhir\" di halaman Cadangan membatalkan perubahan ini.",
		OperatorAdvice: "Jika Anda tidak menduganya, tanyakan kepada pengelola server.",
		RestoreFooter:  "Setiap anggota menerima email ini setelah pemulihan, apa pun pengaturannya.",

		FailingHeading:   "Cadangan tidak sampai ke penyimpanan di luar server",
		Failing:          "Sejak %s, Afloat tidak bisa mengirim cadangan rumah tangga Anda ke penyimpanan di luar server.",
		Reason:           "Penyebab: %s.",
		ServerUnaffected: "Cadangan di server ini tidak terpengaruh.",
		CheckSettings:    "Anda bisa memeriksa pengaturan penyimpanan di luar server di halaman Cadangan.",
		Once:             "Afloat mengirim email ini satu kali, dan mengabari Anda lagi saat sudah berhasil.",
		RecoveredHeading: "Cadangan sampai lagi ke penyimpanan di luar server",
		Recovered:        "Cadangan rumah tangga Anda sampai lagi ke penyimpanan di luar server pada %s. Tidak ada yang perlu Anda lakukan.",
		SwitchFooter:     "Anda menerima email ini karena peringatan cadangan menyala untuk Anda. Anda bisa mengubahnya di Pengaturan, bagian Email.",
		Categories: map[offsite.Category]string{
			offsite.CategoryCannotConnect:  "server penyimpanan tidak bisa dihubungi; periksa alamatnya",
			offsite.CategoryAddressRefused: "alamat ini tidak diizinkan",
			offsite.CategoryUseHTTPS:       "alamatnya harus memakai https",
			offsite.CategoryAccessDenied:   "akses ditolak; periksa kunci akses dan kunci rahasia",
			offsite.CategoryBucketMissing:  "penyimpanan dengan nama ini tidak ditemukan",
			offsite.CategoryWrongRegion:    "wilayah tidak cocok dengan penyimpanan ini",
			offsite.CategoryClockSkew:      "jam server tidak cocok dengan penyedia penyimpanan; minta pengelola server memeriksanya",
			offsite.CategoryNotFound:       "berkas tidak ditemukan setelah dikirim",
			offsite.CategoryBadPassphrase:  "berkas tidak bisa dibuka dengan frasa sandi ini",
			offsite.CategoryOther:          "terjadi hal yang tidak terduga",
		},
	},
}

// alertWords are one recipient's: their catalog, and how an instant is written
// for them. A locale the catalogs lack is en-GB, as mailReader has it.
func alertWords(locale, timeZone string) (lang string, words alertCatalog, instant func(time.Time) string) {
	lang, mail, loc := mailReader(locale, timeZone)
	return lang, alertCatalogs[lang], func(t time.Time) string { return mail.instant(t.In(loc)) }
}

// restoreEvent is what a Restore Alert says.
type restoreEvent struct {
	// undone is an Undo last restore.
	undone bool
	at     time.Time
	// by is the restoring Member's display name, as stored; operator says
	// `afloat restore` did it, and by is then not read.
	by       string
	operator bool
	// takenAt and from are the Backup that was restored.
	takenAt time.Time
	from    alertSource
}

func restoreMail(locale, timeZone string, ev restoreEvent) (email.Message, error) {
	lang, c, instant := alertWords(locale, timeZone)
	heading, what, advice := c.DoneHeading, c.Done, c.DoneAdvice
	if ev.undone {
		heading, what, advice = c.UndoneHeading, c.Undone, c.UndoneAdvice
	}
	who := plainName(ev.by)
	if ev.operator {
		who, advice = c.Operator, c.OperatorAdvice
	}
	return alertMail(email.Page{
		Lang: lang, Heading: heading,
		Paragraphs: []string{
			what,
			fmt.Sprintf(c.When, instant(ev.at)),
			fmt.Sprintf(c.By, who),
			fmt.Sprintf(c.Backup, instant(ev.takenAt), c.Sources[ev.from]),
			advice,
		},
		Footer: c.RestoreFooter,
	})
}

func offsiteFailingMail(locale, timeZone string, since time.Time, category offsite.Category) (email.Message, error) {
	lang, c, instant := alertWords(locale, timeZone)
	reason, ok := c.Categories[category]
	if !ok {
		reason = c.Categories[offsite.CategoryOther]
	}
	check := c.CheckSettings
	if ok && category != offsite.CategoryOther {
		check = c.ServerUnaffected + " " + check
	}
	return alertMail(email.Page{
		Lang: lang, Heading: c.FailingHeading,
		Paragraphs: []string{fmt.Sprintf(c.Failing, instant(since)), fmt.Sprintf(c.Reason, reason), check, c.Once},
		Footer:     c.SwitchFooter,
	})
}

func offsiteRecoveredMail(locale, timeZone string, at time.Time) (email.Message, error) {
	lang, c, instant := alertWords(locale, timeZone)
	return alertMail(email.Page{
		Lang: lang, Heading: c.RecoveredHeading,
		Paragraphs: []string{fmt.Sprintf(c.Recovered, instant(at))},
		Footer:     c.SwitchFooter,
	})
}

func alertMail(page email.Page) (email.Message, error) {
	text, html, err := email.Layout(page)
	if err != nil {
		return email.Message{}, err
	}
	return email.Message{Subject: alertSubjectPrefix + page.Heading, Text: text, HTML: html}, nil
}

// plainName is a display name as a mail's body may carry it (ADR 0009, *What
// mail never does*): without control characters (Unicode category Cc), bidi
// controls and the line and paragraph separators, so it cannot start a line.
func plainName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.In(r, unicode.Bidi_Control, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, name)
}
