package backup

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Gzip is the compressed file: gzip of the JSON bytes. The writer refuses to make
// a file over its own caps (a Backup that could not be restored is not written):
// what the JSON expands to is the second cap, what it compresses to the third.
// The header carries no name and no time, so the same JSON compresses to the same
// bytes within one Go release; the gzip is still never golden, only the JSON is.
func Gzip(raw []byte) ([]byte, error) {
	if int64(len(raw)) > ExpandedMaxBytes {
		return nil, &TooLargeError{Limit: LimitExpandedBytes, Max: ExpandedMaxBytes}
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return nil, fmt.Errorf("backup: compress: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("backup: compress: %w", err)
	}
	if int64(buf.Len()) > BackupFileMaxBytes {
		return nil, &TooLargeError{Limit: LimitUploadBytes, Max: BackupFileMaxBytes}
	}
	return buf.Bytes(), nil
}

// Decode reads a Backup strictly (backup-format.md, "Reading"): gzip whose
// payload is exactly one JSON object followed by end of input, valid UTF-8 with
// no byte-order mark, no key it does not know, no duplicate key, no key missing,
// no value of the wrong type. The version is read first, so a newer file is told
// so whatever else it holds. What it expands to is counted from the bytes
// actually read, never from a size the file declares. It does not judge the
// rows (the per-row rules are a Restore's) and does not check the totals: Verify
// does.
//
// Every refusal but a cap or a newer version is ErrUnreadable, with nothing of
// the file's content in it.
func Decode(r io.Reader) (*File, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, ErrUnreadable
	}
	defer func() { _ = zr.Close() }()
	raw, err := io.ReadAll(io.LimitReader(zr, ExpandedMaxBytes+1))
	if err != nil {
		return nil, ErrUnreadable
	}
	if int64(len(raw)) > ExpandedMaxBytes {
		return nil, &TooLargeError{Limit: LimitExpandedBytes, Max: ExpandedMaxBytes}
	}
	return decodeJSON(raw)
}

func decodeJSON(raw []byte) (*File, error) {
	if !utf8.Valid(raw) || bytes.HasPrefix(raw, []byte("\xef\xbb\xbf")) {
		return nil, ErrUnreadable
	}
	if err := checkVersion(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := checkShape(dec, reflect.TypeFor[File]()); err != nil {
		return nil, ErrUnreadable
	}
	// Exactly one object: anything after it, whitespace aside, is a refusal.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, ErrUnreadable
	}
	var f File
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, ErrUnreadable
	}
	for table, n := range map[string]int{
		"users": len(f.Users), "pockets": len(f.Pockets), "categories": len(f.Categories),
		"budgets": len(f.Budgets), "monthly_budgets": len(f.MonthlyBudgets),
		"allocations": len(f.Allocations), "expenses": len(f.Expenses),
	} {
		if n > RowsMaxPerTable {
			return nil, &TooLargeError{Limit: LimitRows, Max: int64(RowsMaxPerTable), Table: table}
		}
	}
	return &f, nil
}

// checkVersion reads format_version before anything else is looked at. A value
// that is greater than the binary's is BACKUP_FORMAT_TOO_NEW; anything else that
// is not this binary's is unreadable.
func checkVersion(raw []byte) error {
	var head struct {
		FormatVersion json.Number `json:"format_version"`
	}
	if err := json.Unmarshal(raw, &head); err != nil || head.FormatVersion == "" {
		return ErrUnreadable
	}
	v, err := strconv.ParseInt(head.FormatVersion.String(), 10, 64)
	if err != nil {
		// Too big for an int64, or not an integer at all.
		if strings.Trim(head.FormatVersion.String(), "0123456789") == "" {
			return &FormatTooNewError{Version: math.MaxInt, Supported: FormatVersion}
		}
		return ErrUnreadable
	}
	switch {
	case v > FormatVersion:
		return &FormatTooNewError{Version: int(v), Supported: FormatVersion}
	case v != FormatVersion:
		return ErrUnreadable
	}
	return nil
}

// checkShape walks the JSON token stream against t and refuses what Go's decoder
// lets through: an unknown key, a duplicate key, a key left out, and a null where
// the column is not nullable. A pointer is the one place null may stand.
func checkShape(dec *json.Decoder, t reflect.Type) error {
	switch t.Kind() {
	case reflect.Pointer:
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if tok == nil {
			return nil
		}
		// A value follows: put it back by decoding the element from the token
		// already taken.
		return checkValue(dec, t.Elem(), tok)
	default:
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		return checkValue(dec, t, tok)
	}
}

// checkValue judges the value that begins with tok.
func checkValue(dec *json.Decoder, t reflect.Type, tok json.Token) error {
	switch t.Kind() {
	case reflect.String:
		if _, ok := tok.(string); !ok {
			return errShape
		}
	case reflect.Bool:
		if _, ok := tok.(bool); !ok {
			return errShape
		}
	case reflect.Int:
		n, ok := tok.(json.Number)
		if !ok {
			return errShape
		}
		if _, err := strconv.ParseInt(n.String(), 10, 64); err != nil {
			return errShape
		}
	case reflect.Slice:
		if d, ok := tok.(json.Delim); !ok || d != '[' {
			return errShape
		}
		for dec.More() {
			if err := checkShape(dec, t.Elem()); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil { // the closing bracket
			return err
		}
	case reflect.Struct:
		if d, ok := tok.(json.Delim); !ok || d != '{' {
			return errShape
		}
		fields := jsonFields(t)
		seen := make(map[string]bool, len(fields))
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyTok.(string)
			if !ok {
				return errShape
			}
			ft, known := fields[key]
			if !known || seen[key] {
				return errShape
			}
			seen[key] = true
			if err := checkShape(dec, ft); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil { // the closing brace
			return err
		}
		if len(seen) != len(fields) {
			return errShape
		}
	default:
		return errShape
	}
	return nil
}

var errShape = errors.New("backup: the shape is not the format's")

// jsonFields is a struct's keys and their types, an embedded struct's keys
// flattened in as encoding/json does.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	fields := map[string]reflect.Type{}
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct {
			for k, v := range jsonFields(f.Type) {
				fields[k] = v
			}
			continue
		}
		key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if key == "" || key == "-" {
			continue
		}
		fields[key] = f.Type
	}
	return fields
}

// Verify is the proof a reader makes of a decoded file: it is the Household it
// was asked for, and its totals are the sums of its own rows. household_id is the
// session's, never the file's, so a file for another Household is refused
// whoever holds it.
func (f *File) Verify(householdID string) error {
	if f.HouseholdID != householdID {
		return ErrWrongHousehold
	}
	want, err := f.NewTotals()
	if err != nil {
		// A money string that is not one is a file that is not a Backup.
		return ErrUnreadable
	}
	if !reflect.DeepEqual(want, f.Totals) {
		return ErrTotalsMismatch
	}
	return nil
}
