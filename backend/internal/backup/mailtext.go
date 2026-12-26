package backup

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/kerti/afloat/backend/internal/email"
)

// The words of a Backup mail (ADR 0009, *Exceptions to the rules*): the one
// place the backend owns a user-facing string, in en-GB and id-ID, en-GB the
// fallback, in the recipient's locale and time zone. A subject holds catalog
// text and a server-formatted instant only, nothing a Member typed, and a body
// holds nothing a Member typed either: never the passphrase, a link or a word
// about spending.

const fallbackLocale = "en-GB"

type mailCatalog struct {
	// A subject takes the Backup's instant.
	Subject, SubjectTooLarge string
	Heading, HeadingTooLarge string
	// Attached takes the instant.
	Attached, HowToOpen, KeepPassphrase string
	// TooLarge takes the instant and the size.
	TooLarge, HowToGet string
	// Why the mail came: a scheduled one, or Send a Backup now.
	FooterScheduled, FooterAsked string

	// instant formats a time already in the recipient's zone.
	instant func(time.Time) string
	// decimal is the decimal separator of a size.
	decimal string
}

var indonesianMonths = [...]string{
	"Januari", "Februari", "Maret", "April", "Mei", "Juni",
	"Juli", "Agustus", "September", "Oktober", "November", "Desember",
}

var mailCatalogs = map[string]mailCatalog{
	"en-GB": {
		Subject:         "Your Afloat Backup, %s",
		SubjectTooLarge: "Your Afloat Backup from %s is too large to attach",
		Heading:         "Your Backup",
		HeadingTooLarge: "Your Backup is too large to attach",
		Attached:        "Attached is your Household's Backup, taken on %s.",
		HowToOpen: "The file is encrypted. \"Restore from a file\" on the Backups page accepts it and asks for your " +
			"Backup passphrase. You can also decrypt it yourself with age -d.",
		KeepPassphrase: "Keep that passphrase safe. Without it, no one can open this file.",
		TooLarge:       "Your Household's Backup taken on %s is %s, which is too large to attach to this mail.",
		HowToGet: "To keep a copy, use Download on the Backups page. Off-site storage can also keep encrypted " +
			"copies away from this server.",
		FooterScheduled: "You get this because Backups by mail is on for you. You can change it in Settings, under Mail.",
		FooterAsked:     "You asked for this mail in Afloat.",
		instant:         func(t time.Time) string { return t.Format("2 January 2006 at 15:04 MST") },
		decimal:         ".",
	},
	"id-ID": {
		Subject:         "Cadangan Afloat Anda, %s",
		SubjectTooLarge: "Cadangan Afloat Anda dari %s terlalu besar untuk dilampirkan",
		Heading:         "Cadangan Anda",
		HeadingTooLarge: "Cadangan Anda terlalu besar untuk dilampirkan",
		Attached:        "Terlampir cadangan rumah tangga Anda, dibuat pada %s.",
		HowToOpen: "Berkas ini terenkripsi. \"Pulihkan dari berkas\" di halaman Cadangan menerimanya dan meminta " +
			"frasa sandi cadangan Anda. Anda juga bisa mendekripsinya sendiri dengan age -d.",
		KeepPassphrase: "Simpan frasa sandi itu dengan aman. Tanpanya, tak seorang pun dapat membuka berkas ini.",
		TooLarge:       "Cadangan rumah tangga Anda yang dibuat pada %s berukuran %s, terlalu besar untuk dilampirkan pada email ini.",
		HowToGet: "Untuk menyimpan salinannya, pakai \"Unduh\" di halaman Cadangan. Cadangan di luar server juga " +
			"dapat menyimpan salinan terenkripsi di luar server ini.",
		FooterScheduled: "Anda menerima email ini karena cadangan lewat email menyala untuk Anda. Anda bisa mengubahnya di Pengaturan, bagian Email.",
		FooterAsked:     "Anda meminta email ini di Afloat.",
		instant: func(t time.Time) string {
			return fmt.Sprintf("%d %s %d pukul %s", t.Day(), indonesianMonths[t.Month()-1], t.Year(), t.Format("15.04 MST"))
		},
		decimal: ",",
	},
}

// mailReader is how a recipient reads: their locale and its catalog, en-GB when
// the catalogs do not know it, and their time zone, UTC when it cannot be
// loaded.
func mailReader(locale, timeZone string) (string, mailCatalog, *time.Location) {
	c, ok := mailCatalogs[locale]
	if !ok {
		locale, c = fallbackLocale, mailCatalogs[fallbackLocale]
	}
	loc, err := time.LoadLocation(timeZone)
	if err != nil || timeZone == "" {
		loc = time.UTC
	}
	return locale, c, loc
}

// backupMail is the text of a mail about one Backup, for a recipient of this
// locale and time zone: with the file attached, or saying it is too large to be.
// The caller adds the address and the file.
func backupMail(locale, timeZone string, taken time.Time, attached bool, size int64, asked bool) (email.Message, error) {
	locale, c, loc := mailReader(locale, timeZone)
	when := c.instant(taken.In(loc))

	subject, page := c.Subject, email.Page{
		Lang: locale, Heading: c.Heading,
		Paragraphs: []string{fmt.Sprintf(c.Attached, when), c.HowToOpen, c.KeepPassphrase},
		Footer:     c.FooterScheduled,
	}
	if !attached {
		subject, page.Heading = c.SubjectTooLarge, c.HeadingTooLarge
		page.Paragraphs = []string{fmt.Sprintf(c.TooLarge, when, megabytes(size, c.decimal)), c.HowToGet}
	}
	if asked {
		page.Footer = c.FooterAsked
	}
	text, html, err := email.Layout(page)
	if err != nil {
		return email.Message{}, err
	}
	return email.Message{Subject: fmt.Sprintf(subject, when), Text: text, HTML: html}, nil
}

// megabytes is a size to one decimal in megabytes of 1,048,576 bytes, as the
// limit is counted (M9), rounded up so a file over the limit never reads as
// within it.
func megabytes(size int64, decimal string) string {
	tenths := math.Ceil(float64(size) * 10 / (1 << 20))
	return strings.Replace(strconv.FormatFloat(tenths/10, 'f', 1, 64), ".", decimal, 1) + " MB"
}
