package source

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/RobBrazier/readflow/internal/config"
)

// a sqlite app.db and calibre db shaped like calibre-web-automated's,
// with reading timestamps stored the way SQLAlchemy writes them, so the
// queries and the Time scanning are exercised against the real spellings
func sourceDatabases(t *testing.T) (calibreDb, appDb string) {
	t.Helper()
	dir := t.TempDir()
	calibreDb = filepath.Join(dir, "metadata.db")
	appDb = filepath.Join(dir, "app.db")

	calibre, err := sql.Open("sqlite", calibreDb)
	if err != nil {
		t.Fatalf("open calibre db: %v", err)
	}
	defer calibre.Close()
	for _, statement := range []string{
		`CREATE TABLE books (id INTEGER PRIMARY KEY, title TEXT, series_index REAL)`,
		`CREATE TABLE series (id INTEGER PRIMARY KEY, name TEXT)`,
		`CREATE TABLE books_series_link (book INTEGER, series INTEGER)`,
		`CREATE TABLE identifiers (id INTEGER PRIMARY KEY, book INTEGER, type TEXT, val TEXT)`,
		`CREATE TABLE custom_columns (id INTEGER PRIMARY KEY, label TEXT)`,
	} {
		if _, err := calibre.Exec(statement); err != nil {
			t.Fatalf("create calibre table: %v", err)
		}
	}
	if _, err := calibre.Exec(`INSERT INTO custom_columns (id, label) VALUES (5, 'chapters')`); err != nil {
		t.Fatalf("insert custom column: %v", err)
	}
	if _, err := calibre.Exec(`CREATE TABLE custom_column_5 (id INTEGER PRIMARY KEY, book INTEGER, value INTEGER)`); err != nil {
		t.Fatalf("create custom column table: %v", err)
	}
	for _, statement := range []string{
		`INSERT INTO books (id, title, series_index) VALUES (1, 'The Hobbit', 1.0), (2, 'The Two Towers', 2.0), (3, 'Standalone', 1.0)`,
		`INSERT INTO series (id, name) VALUES (7, 'The Lord of the Rings')`,
		`INSERT INTO books_series_link (book, series) VALUES (1, 7), (2, 7)`,
	} {
		if _, err := calibre.Exec(statement); err != nil {
			t.Fatalf("seed calibre table: %v", err)
		}
	}

	app, err := sql.Open("sqlite", appDb)
	if err != nil {
		t.Fatalf("open app db: %v", err)
	}
	defer app.Close()
	for _, statement := range []string{
		`CREATE TABLE book_read_link (id INTEGER PRIMARY KEY, book_id INTEGER, user_id INTEGER, read_status INTEGER, last_modified DATETIME, last_time_started_reading DATETIME)`,
		`CREATE TABLE kobo_reading_state (id INTEGER PRIMARY KEY, user_id INTEGER, book_id INTEGER, last_modified DATETIME)`,
		`CREATE TABLE kobo_bookmark (id INTEGER PRIMARY KEY, kobo_reading_state_id INTEGER, last_modified DATETIME, progress_percent REAL)`,
	} {
		if _, err := app.Exec(statement); err != nil {
			t.Fatalf("create app table: %v", err)
		}
	}
	return calibreDb, appDb
}

// cwaTimestamp formats a timestamp the way calibre-web's SQLAlchemy
// layer stores them: microseconds and a +00:00 offset
func cwaTimestamp(daysAgo int) string {
	return time.Now().AddDate(0, 0, -daysAgo).UTC().Format("2006-01-02 15:04:05.000000+00:00")
}

func seedReads(t *testing.T, appDb string) {
	t.Helper()
	app, err := sql.Open("sqlite", appDb)
	if err != nil {
		t.Fatalf("open app db: %v", err)
	}
	defer app.Close()

	seed := func(query string, args ...any) {
		t.Helper()
		if _, err := app.Exec(query, args...); err != nil {
			t.Fatalf("seed %s: %v", query, err)
		}
	}
	// book 1: in progress, started and updated recently
	seed(`INSERT INTO book_read_link (book_id, user_id, read_status, last_modified, last_time_started_reading)
		VALUES (1, 1, 2, ?, ?)`, cwaTimestamp(1), cwaTimestamp(20))
	seed(`INSERT INTO kobo_reading_state (user_id, book_id, last_modified) VALUES (1, 1, ?)`, cwaTimestamp(1))
	seed(`INSERT INTO kobo_bookmark (kobo_reading_state_id, progress_percent) VALUES (1, 42.0)`)
	// book 2: finished - the finished time is the status change
	seed(`INSERT INTO book_read_link (book_id, user_id, read_status, last_modified, last_time_started_reading)
		VALUES (2, 1, 1, ?, ?)`, cwaTimestamp(2), cwaTimestamp(30))
	seed(`INSERT INTO kobo_reading_state (user_id, book_id, last_modified) VALUES (1, 2, ?)`, cwaTimestamp(2))
	seed(`INSERT INTO kobo_bookmark (kobo_reading_state_id, progress_percent) VALUES (2, 100.0)`)
	// book 3: in progress but never recorded a start time
	seed(`INSERT INTO book_read_link (book_id, user_id, read_status, last_modified)
		VALUES (3, 1, 2, ?)`, cwaTimestamp(1))
	seed(`INSERT INTO kobo_reading_state (user_id, book_id, last_modified) VALUES (1, 3, ?)`, cwaTimestamp(1))
	seed(`INSERT INTO kobo_bookmark (kobo_reading_state_id, progress_percent) VALUES (3, 10.0)`)
}

func databaseSourceWith(t *testing.T, calibreDb, appDb, chapterColumn string) *databaseSource {
	t.Helper()
	for key, value := range map[string]any{
		"source.database.calibre":        calibreDb,
		"source.database.calibre_web":    appDb,
		"source.database.chapter_column": chapterColumn,
	} {
		if err := config.Set(key, value); err != nil {
			t.Fatalf("set %s: %v", key, err)
		}
	}
	return NewDatabaseSource(7).(*databaseSource)
}

// the historical docker default COLUMN_CHAPTER=false disables chapter
// counts instead of naming a column
func TestDatabaseSourceChapterColumnDisabled(t *testing.T) {
	calibreDb, appDb := sourceDatabases(t)
	seedReads(t, appDb)

	source := databaseSourceWith(t, calibreDb, appDb, "false")
	books, err := source.GetRecentReads()
	if err != nil {
		t.Fatalf("GetRecentReads() error: %v", err)
	}
	if len(books) != 3 {
		t.Fatalf("expected 3 recent reads, got %d", len(books))
	}
	for _, context := range books {
		if context.Current.ChapterCount != nil {
			t.Errorf("%s chapter count = %v, want nil when chapters are disabled", context.Current.BookName, *context.Current.ChapterCount)
		}
	}
}

func TestDatabaseSourceReadingTimes(t *testing.T) {
	calibreDb, appDb := sourceDatabases(t)
	seedReads(t, appDb)

	source := databaseSourceWith(t, calibreDb, appDb, "")
	books, err := source.GetRecentReads()
	if err != nil {
		t.Fatalf("GetRecentReads() error: %v", err)
	}
	if len(books) != 3 {
		t.Fatalf("expected 3 recent reads, got %d", len(books))
	}
	byTitle := map[string]Book{}
	for _, context := range books {
		byTitle[context.Current.BookName] = context.Current
	}

	// started reading three weeks ago, progress updated yesterday,
	// and no finished time while it's still in progress
	inProgress := byTitle["The Hobbit"]
	if got := inProgress.StartedAt.Time.UTC().Format(time.DateOnly); got != time.Now().AddDate(0, 0, -20).UTC().Format(time.DateOnly) {
		t.Errorf("StartedAt = %v, want the day it was started", got)
	}
	if got := inProgress.LastUpdated.Time.UTC().Format(time.DateOnly); got != time.Now().AddDate(0, 0, -1).UTC().Format(time.DateOnly) {
		t.Errorf("LastUpdated = %v, want the last progress update", got)
	}
	if !inProgress.FinishedAt.IsZero() {
		t.Errorf("FinishedAt = %v, want zero while in progress", inProgress.FinishedAt.Time)
	}

	// finished two days ago: the finished time is the status change
	finished := byTitle["The Two Towers"]
	if got := finished.FinishedAt.Time.UTC().Format(time.DateOnly); got != time.Now().AddDate(0, 0, -2).UTC().Format(time.DateOnly) {
		t.Errorf("FinishedAt = %v, want the day the status flipped", got)
	}
	if got := finished.StartedAt.Time.UTC().Format(time.DateOnly); got != time.Now().AddDate(0, 0, -30).UTC().Format(time.DateOnly) {
		t.Errorf("StartedAt = %v, want the day it was started", got)
	}

	// no start time recorded: the zero Time means "unknown"
	neverStarted := byTitle["Standalone"]
	if !neverStarted.StartedAt.IsZero() {
		t.Errorf("StartedAt = %v, want zero when the source never recorded one", neverStarted.StartedAt.Time)
	}
	if got := neverStarted.LastUpdated.Time.UTC().Format(time.DateOnly); got != time.Now().AddDate(0, 0, -1).UTC().Format(time.DateOnly) {
		t.Errorf("LastUpdated = %v, want the last progress update", got)
	}
}

func TestDatabaseSourceChapterColumn(t *testing.T) {
	calibreDb, appDb := sourceDatabases(t)
	seedReads(t, appDb)

	calibre, err := sql.Open("sqlite", calibreDb)
	if err != nil {
		t.Fatalf("open calibre db: %v", err)
	}
	if _, err := calibre.Exec(`INSERT INTO custom_column_5 (book, value) VALUES (1, 19), (2, 21)`); err != nil {
		t.Fatalf("seed chapter counts: %v", err)
	}
	calibre.Close()

	source := databaseSourceWith(t, calibreDb, appDb, "custom_column_5")
	books, err := source.GetRecentReads()
	if err != nil {
		t.Fatalf("GetRecentReads() error: %v", err)
	}
	if len(books) != 3 {
		t.Fatalf("expected 3 recent reads, got %d", len(books))
	}
	for _, context := range books {
		if context.Current.BookName == "Standalone" && context.Current.ChapterCount != nil {
			t.Errorf("Standalone chapter count = %v, want nil", *context.Current.ChapterCount)
		}
		if context.Current.BookName == "The Hobbit" && (context.Current.ChapterCount == nil || *context.Current.ChapterCount != 19) {
			t.Errorf("The Hobbit chapter count = %v, want 19", context.Current.ChapterCount)
		}
		if context.Current.BookName == "Standalone" {
			continue // no start time recorded in the fixture
		}
		if context.Current.StartedAt.IsZero() {
			t.Errorf("%s lost its started time with the chapters column enabled", context.Current.BookName)
		}
	}
}
