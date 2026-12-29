package source

import (
	"database/sql/driver"
	"fmt"
	"time"
)

// Time is a reading timestamp from the source database. app.db stores
// datetimes as assorted sqlite spellings (naive and zoned, with and
// without fractional seconds), so they are scanned through here instead
// of straight into a time.Time. The zero Time means "unknown" - sources
// that don't provide timestamps (the CWA API) leave it untouched.
type Time struct {
	time.Time
}

// timeLayouts covers what calibre-web's SQLAlchemy layer writes into
// app.db: aware datetimes with an offset, naive ones, RFC3339 and bare
// dates. Naive values are treated as UTC
var timeLayouts = []string{
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02T15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999-0700",
	"2006-01-02T15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

func (t *Time) Scan(value any) error {
	if value == nil {
		t.Time = time.Time{}
		return nil
	}
	// drivers with DATETIME column types parse the stored text
	// themselves; everything else arrives as a string
	if parsed, ok := value.(time.Time); ok {
		t.Time = parsed
		return nil
	}
	text, ok := value.(string)
	if !ok {
		// some drivers hand back []byte
		if bytes, ok := value.([]byte); ok {
			text = string(bytes)
		} else {
			return fmt.Errorf("unsupported timestamp type %T", value)
		}
	}
	for _, layout := range timeLayouts {
		if parsed, err := time.Parse(layout, text); err == nil {
			t.Time = parsed
			return nil
		}
	}
	return fmt.Errorf("unrecognised timestamp %q", text)
}

func (t Time) Value() (driver.Value, error) {
	return t.Time, nil
}
