package target

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RobBrazier/readflow/internal/source"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// a fake GraphQL server that answers the lookup queries with a known
// reading state, records which query and variables each request used,
// and counts how many mutation calls arrive
type fakeGraphQL struct {
	mu             sync.Mutex
	mutations      int
	privacy        *int
	privacyQueries int
	lookups        []string         // operation names of the user_books lookups
	emptyBooks     bool             // serve no user_books, like a book not on the account
	emptyReads     bool             // serve a user_book without reads, like one never started
	noEditionMatch bool             // serve no editions for the edition lookup, like an unknown id
	tracked        []map[string]any // variables of the TrackUserBook mutations
	started        []map[string]any // variables of the StartBookProgress mutations
	finished       []map[string]any // variables of the FinishBookProgress mutations
	updated        []map[string]any // variables of the UpdateBookProgress mutations
}

func (f *fakeGraphQL) handler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	w.Header().Set("Content-Type", "application/json")

	switch {
	case strings.Contains(body.Query, "GetAccountPrivacy"):
		f.mu.Lock()
		f.privacyQueries++
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"me": []map[string]any{
					{"account_privacy_setting_id": 3}, // private
				},
			},
		})
	case strings.Contains(body.Query, "GetUserBooksBatch"):
		f.mu.Lock()
		f.lookups = append(f.lookups, body.Query)
		// one row shape per identifier list, each with its own remote
		// progress, so matching against the wrong list shows up
		userBook := func(progress float64, withReads bool) map[string]any {
			row := map[string]any{
				"id":        12,
				"status_id": 2, // in progress
				"book_id":   42,
				"book":      map[string]any{"id": 42, "slug": "the-hobbit", "title": "The Hobbit"},
				"edition":   map[string]any{"id": 7, "pages": 100},
			}
			reads := []any{}
			if withReads {
				reads = []any{map[string]any{
					"id":         9,
					"progress":   progress,
					"started_at": "2026-01-15",
					"edition":    map[string]any{"id": 7, "pages": 100},
				}}
			}
			row["user_book_reads"] = reads
			return row
		}
		byEdition := []any{userBook(30, true)}
		byBookId := []any{userBook(40, true)}
		bySlug := []any{userBook(50, true)}
		if f.emptyBooks {
			byEdition, byBookId, bySlug = nil, nil, nil
		} else if f.emptyReads {
			byEdition[0] = userBook(30, false)
			byBookId[0] = userBook(40, false)
			bySlug[0] = userBook(50, false)
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"me": []map[string]any{{
					"bySlug":    bySlug,
					"byBookId":  byBookId,
					"byEdition": byEdition,
				}},
			},
		})
	case strings.Contains(body.Query, "GetBookIdByEdition"):
		editions := []map[string]any{{"book_id": 42}}
		if f.noEditionMatch {
			editions = nil
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"editions": editions,
			},
		})
	case strings.Contains(body.Query, "mutation"):
		f.mu.Lock()
		f.mutations++
		// ChangeBookStatus and TrackUserBook create or move the book,
		// and must carry the account's privacy setting with it
		if strings.Contains(body.Query, "ChangeBookStatus") || strings.Contains(body.Query, "TrackUserBook") {
			if privacy, ok := body.Variables["privacySettingId"].(float64); ok {
				id := int(privacy)
				f.privacy = &id
			}
		}
		switch {
		case strings.Contains(body.Query, "TrackUserBook"):
			f.tracked = append(f.tracked, body.Variables)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"insert_user_book": map[string]any{
						"error": nil,
						"user_book": map[string]any{
							"id":      55,
							"edition": map[string]any{"id": 7, "pages": 100},
						},
					},
				},
			})
		case strings.Contains(body.Query, "StartBookProgress"):
			f.started = append(f.started, body.Variables)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"insert_user_book_read": map[string]any{"id": 77},
				},
			})
		case strings.Contains(body.Query, "UpdateBookProgress"):
			f.updated = append(f.updated, body.Variables)
			_, _ = w.Write([]byte(`{"data": {}}`))
		case strings.Contains(body.Query, "FinishBookProgress"):
			f.finished = append(f.finished, body.Variables)
			_, _ = w.Write([]byte(`{"data": {}}`))
		default:
			f.mu.Unlock()
			_, _ = w.Write([]byte(`{"data": {}}`))
			return
		}
		f.mu.Unlock()
	default:
		_, _ = w.Write([]byte(`{"data": {}}`))
	}
}

func hardcoverTarget(t *testing.T, dryRun bool) (*HardcoverTarget, *fakeGraphQL) {
	t.Helper()
	fake := &fakeGraphQL{}
	target := hardcoverTargetWithFake(t, fake, dryRun)
	// prefetch the fixture's remote state like a real run would
	prepareHardcover(t, target, testBook(0))
	return target, fake
}

func hardcoverTargetWithFake(t *testing.T, fake *fakeGraphQL, dryRun bool) *HardcoverTarget {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(server.Close)

	target := NewHardcoverTarget(context.Background(), dryRun).(*HardcoverTarget)
	target.ApiUrl = server.URL
	return target
}

func prepareHardcover(t *testing.T, target *HardcoverTarget, book source.BookContext) {
	t.Helper()
	if err := target.Prepare([]source.BookContext{book}); err != nil {
		t.Fatalf("Prepare() error: %v", err)
	}
}

func pointer[T any](value T) *T { return &value }

func testBook(progress float64) source.BookContext {
	return source.BookContext{Current: source.Book{
		BookName:        "The Hobbit",
		HardcoverSlug:   pointer("the-hobbit"),
		ProgressPercent: &progress,
	}}
}

func TestHardcoverTargetDryRun(t *testing.T) {
	// remote progress is 50 (see the fake server); the cases below
	// describe what the local side knows
	tests := []struct {
		name          string
		localPercent  float64
		wantMutations int
		wantOutcome   Outcome
	}{
		{"up to date", 50.0, 0, OutcomeUpToDate},
		{"stale progress", 80.0, 0, OutcomeUpdated},
		{"finished", 100.0, 0, OutcomeUpdated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, fake := hardcoverTarget(t, true)
			outcome, err := target.UpdateReadStatus(testBook(tt.localPercent))
			if err != nil {
				t.Fatalf("UpdateReadStatus() error: %v", err)
			}
			if outcome != tt.wantOutcome {
				t.Errorf("UpdateReadStatus() outcome = %v, want %v", outcome, tt.wantOutcome)
			}
			if fake.mutations != tt.wantMutations {
				t.Errorf("dry run sent %d mutations, want %d", fake.mutations, tt.wantMutations)
			}
		})
	}
}

func TestHardcoverTargetLive(t *testing.T) {
	tests := []struct {
		name          string
		localPercent  float64
		wantMutations int
		wantOutcome   Outcome
	}{
		// already up to date: the read query happens, but no mutation
		{"up to date", 50.0, 0, OutcomeUpToDate},
		// stale progress: one UpdateBookProgress (the status already matches)
		{"stale progress", 80.0, 1, OutcomeUpdated},
		// finishing: FinishBookProgress plus ChangeBookStatus
		{"finished", 100.0, 2, OutcomeUpdated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, fake := hardcoverTarget(t, false)
			outcome, err := target.UpdateReadStatus(testBook(tt.localPercent))
			if err != nil {
				t.Fatalf("UpdateReadStatus() error: %v", err)
			}
			if outcome != tt.wantOutcome {
				t.Errorf("UpdateReadStatus() outcome = %v, want %v", outcome, tt.wantOutcome)
			}
			if fake.mutations != tt.wantMutations {
				t.Errorf("live mode sent %d mutations, want %d", fake.mutations, tt.wantMutations)
			}
		})
	}
}

// the account's privacy setting (3 = private, from the fake server) must
// reach the write that can create the book on the account; a plain
// progress update mutates an existing book and carries no privacy
func TestHardcoverTargetPrivacy(t *testing.T) {
	target, fake := hardcoverTarget(t, false)
	if _, err := target.UpdateReadStatus(testBook(100.0)); err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	if fake.privacy == nil {
		t.Fatalf("no ChangeBookStatus mutation carried a privacy setting")
	}
	if *fake.privacy != 3 {
		t.Errorf("privacy setting %d sent, want the account's 3", *fake.privacy)
	}
}

// the privacy setting is fetched once per run, not per book
func TestHardcoverTargetPrivacyFetchedOnce(t *testing.T) {
	target, fake := hardcoverTarget(t, false)

	for i := 0; i < 3; i++ {
		if _, err := target.UpdateReadStatus(testBook(80.0)); err != nil {
			t.Fatalf("UpdateReadStatus() error: %v", err)
		}
	}
	if fake.privacyQueries != 1 {
		t.Errorf("privacy setting queried %d times, want 1", fake.privacyQueries)
	}
	if fake.mutations != 3 {
		t.Errorf("expected 3 mutations (one update per book), got %d", fake.mutations)
	}
}

// a book with hardcover identifiers that isn't on the account yet is
// added: the user_book is created (respecting the account's privacy
// setting) and the local progress becomes its first read, so the next
// run updates the book like any other
func TestHardcoverTargetStartTracking(t *testing.T) {
	tests := []struct {
		name          string
		localPercent  float64
		wantMutations int
		wantStatus    int
		wantOutcome   Outcome
	}{
		// tracking + starting the read
		{"in progress", 80.0, 2, 2, OutcomeUpdated},
		// tracking + the read + finishing it
		{"finished", 100.0, 3, 3, OutcomeUpdated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeGraphQL{emptyBooks: true}
			server := httptest.NewServer(http.HandlerFunc(fake.handler))
			t.Cleanup(server.Close)

			target := NewHardcoverTarget(context.Background(), false).(*HardcoverTarget)
			target.ApiUrl = server.URL

			book := testBook(tt.localPercent)
			book.Current.HardcoverEditionID = pointer("7")
			outcome, err := target.UpdateReadStatus(book)
			if err != nil {
				t.Fatalf("UpdateReadStatus() error: %v", err)
			}
			if outcome != tt.wantOutcome {
				t.Errorf("UpdateReadStatus() outcome = %v, want %v", outcome, tt.wantOutcome)
			}
			if fake.mutations != tt.wantMutations {
				t.Errorf("expected %d mutations for an untracked book, got %d", tt.wantMutations, fake.mutations)
			}
			if len(fake.tracked) != 1 {
				t.Fatalf("expected 1 TrackUserBook mutation, got %d", len(fake.tracked))
			}
			if bookId, _ := fake.tracked[0]["bookId"].(float64); int(bookId) != 42 {
				t.Errorf("TrackUserBook bookId = %v, want 42 (resolved by edition)", fake.tracked[0]["bookId"])
			}
			if editionId, _ := fake.tracked[0]["editionId"].(float64); int(editionId) != 7 {
				t.Errorf("TrackUserBook editionId = %v, want 7", fake.tracked[0]["editionId"])
			}
			if status, _ := fake.tracked[0]["status"].(float64); int(status) != tt.wantStatus {
				t.Errorf("TrackUserBook status = %v, want %d", fake.tracked[0]["status"], tt.wantStatus)
			}
			if fake.privacy == nil || *fake.privacy != 3 {
				t.Errorf("privacy setting %v sent, want the account's 3", fake.privacy)
			}
			if len(fake.started) == 1 {
				// the read hangs off the user's book (55), not the book (42)
				if userBookId, _ := fake.started[0]["bookId"].(float64); int(userBookId) != 55 {
					t.Errorf("StartBookProgress user_book_id = %v, want 55", fake.started[0]["bookId"])
				}
			}
		})
	}
}

// in dry-run, an untracked book is reported as a would-be change, but
// nothing is sent
func TestHardcoverTargetStartTrackingDryRun(t *testing.T) {
	fake := &fakeGraphQL{emptyBooks: true}
	server := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(server.Close)

	target := NewHardcoverTarget(context.Background(), true).(*HardcoverTarget)
	target.ApiUrl = server.URL

	book := testBook(80.0)
	book.Current.HardcoverEditionID = pointer("7")
	outcome, err := target.UpdateReadStatus(book)
	if err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	if outcome != OutcomeUpdated {
		t.Errorf("expected the untracked book to count as updated, got %v", outcome)
	}
	if fake.mutations != 0 {
		t.Errorf("dry run sent %d mutations, want 0", fake.mutations)
	}
}

// starting a new book requires a hardcover-edition: without one the
// created read would have no page counts to measure progress by
func TestHardcoverTargetStartTrackingRequiresEdition(t *testing.T) {
	tests := []struct {
		name string
		book source.BookContext
	}{
		// a slug is no longer enough on its own
		{"slug only", testBook(80.0)},
		// the edition is known, but it doesn't match anything on Hardcover
		{"edition not found", func() source.BookContext {
			book := testBook(80.0)
			book.Current.HardcoverEditionID = pointer("99")
			return book
		}()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeGraphQL{emptyBooks: true, noEditionMatch: tt.name == "edition not found"}
			server := httptest.NewServer(http.HandlerFunc(fake.handler))
			t.Cleanup(server.Close)

			target := NewHardcoverTarget(context.Background(), false).(*HardcoverTarget)
			target.ApiUrl = server.URL

			outcome, err := target.UpdateReadStatus(tt.book)
			if err != nil {
				t.Fatalf("UpdateReadStatus() error: %v", err)
			}
			if outcome != OutcomeSkipped {
				t.Errorf("expected the book to be skipped, got %v", outcome)
			}
			if fake.mutations != 0 {
				t.Errorf("expected no mutations for an untrackable book, got %d", fake.mutations)
			}
		})
	}
}

// a tracked book that has never been started gets its first read on the
// user's book (id 12), not on the book itself (id 42)
func TestHardcoverTargetStartProgressUsesUserBook(t *testing.T) {
	fake := &fakeGraphQL{emptyReads: true}
	target := hardcoverTargetWithFake(t, fake, false)

	book := testBook(80.0)
	prepareHardcover(t, target, book)

	outcome, err := target.UpdateReadStatus(book)
	if err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	if outcome != OutcomeUpdated {
		t.Errorf("expected the book to be updated, got %v", outcome)
	}
	if len(fake.started) != 1 {
		t.Fatalf("expected 1 StartBookProgress mutation, got %d", len(fake.started))
	}
	if userBookId, _ := fake.started[0]["bookId"].(float64); int(userBookId) != 12 {
		t.Errorf("StartBookProgress user_book_id = %v, want 12", fake.started[0]["bookId"])
	}
}

// the summary line carries the source's reading dates, so dry-runs and
// live runs both show what the writes would carry
func TestHardcoverTargetLogsSourceTimes(t *testing.T) {
	var output bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&output)
	t.Cleanup(func() { log.Logger = previous })

	target, _ := hardcoverTarget(t, true)
	book := testBook(100.0)
	book.Current.StartedAt = source.Time{Time: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)}
	book.Current.FinishedAt = source.Time{Time: time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)}

	if _, err := target.UpdateReadStatus(book); err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	line := output.String()
	for _, want := range []string{`"startedAt":"2026-11-01"`, `"finishedAt":"2026-12-20"`} {
		if !strings.Contains(line, want) {
			t.Errorf("expected the log line to contain %s, got: %s", want, line)
		}
	}
}

// quiet hides the "Up to date" lines but not the would-be changes or
// the outcome
func TestHardcoverTargetQuiet(t *testing.T) {
	var output bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&output)
	t.Cleanup(func() { log.Logger = previous })

	target, _ := hardcoverTarget(t, true)
	target.SetQuiet(true)

	outcome, err := target.UpdateReadStatus(testBook(80.0))
	if err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	if outcome != OutcomeUpdated {
		t.Errorf("expected the stale book to still count as updated, got %v", outcome)
	}
	if !strings.Contains(output.String(), "Would update progress") {
		t.Errorf("expected the would-be change to still log, got: %s", output.String())
	}

	output.Reset()
	if outcome, err := target.UpdateReadStatus(testBook(50.0)); err != nil || outcome != OutcomeUpToDate {
		t.Fatalf("expected the up-to-date outcome, got %v (%v)", outcome, err)
	}
	if strings.Contains(output.String(), "Up to date") {
		t.Errorf("expected quiet to hide the up-to-date line, got: %s", output.String())
	}
}

// the three read-date cases, driven by source timestamps: a first read
// starts on the source's date, an in-progress update keeps the remote
// start, and finishing takes started and finished from the source
func TestHardcoverTargetSourceTimes(t *testing.T) {
	t.Run("start uses the source's started time", func(t *testing.T) {
		fake := &fakeGraphQL{emptyReads: true}
		target := hardcoverTargetWithFake(t, fake, false)
		book := testBook(80.0)
		book.Current.HardcoverEditionID = pointer("7")
		book.Current.StartedAt = source.Time{Time: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
		if _, err := target.UpdateReadStatus(book); err != nil {
			t.Fatalf("UpdateReadStatus() error: %v", err)
		}
		if startedAt, _ := fake.started[0]["startedAt"].(string); startedAt != "2026-11-01" {
			t.Errorf("StartBookProgress startedAt = %v, want 2026-11-01", fake.started[0]["startedAt"])
		}
	})

	t.Run("updates keep the remote started time", func(t *testing.T) {
		target, fake := hardcoverTarget(t, false)
		book := testBook(80.0)
		book.Current.StartedAt = source.Time{Time: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
		if _, err := target.UpdateReadStatus(book); err != nil {
			t.Fatalf("UpdateReadStatus() error: %v", err)
		}
		// the remote read in the fixture started on 2026-01-15; the
		// source's start must not overwrite it
		if startedAt, _ := fake.updated[0]["startedAt"].(string); startedAt != "2026-01-15" {
			t.Errorf("UpdateBookProgress startedAt = %v, want the remote read's 2026-01-15", fake.updated[0]["startedAt"])
		}
	})

	t.Run("finishing uses the source's started and finished times", func(t *testing.T) {
		target, fake := hardcoverTarget(t, false)
		book := testBook(100.0)
		book.Current.StartedAt = source.Time{Time: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
		book.Current.FinishedAt = source.Time{Time: time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)}
		if _, err := target.UpdateReadStatus(book); err != nil {
			t.Fatalf("UpdateReadStatus() error: %v", err)
		}
		if len(fake.finished) != 1 {
			t.Fatalf("expected 1 FinishBookProgress mutation, got %d", len(fake.finished))
		}
		if startedAt, _ := fake.finished[0]["startedAt"].(string); startedAt != "2026-11-01" {
			t.Errorf("FinishBookProgress startedAt = %v, want 2026-11-01", fake.finished[0]["startedAt"])
		}
		if finishedAt, _ := fake.finished[0]["finishedAt"].(string); finishedAt != "2026-12-20" {
			t.Errorf("FinishBookProgress finishedAt = %v, want 2026-12-20", fake.finished[0]["finishedAt"])
		}
	})
}

// an untracked book added to the account gets its read dates from the
// source as well
func TestHardcoverTargetStartTrackingUsesSourceTimes(t *testing.T) {
	fake := &fakeGraphQL{emptyBooks: true}
	server := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(server.Close)

	target := NewHardcoverTarget(context.Background(), false).(*HardcoverTarget)
	target.ApiUrl = server.URL

	book := testBook(100.0)
	book.Current.HardcoverEditionID = pointer("7")
	book.Current.StartedAt = source.Time{Time: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
	book.Current.FinishedAt = source.Time{Time: time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)}

	if _, err := target.UpdateReadStatus(book); err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	if startedAt, _ := fake.started[0]["startedAt"].(string); startedAt != "2026-11-01" {
		t.Errorf("StartBookProgress startedAt = %v, want 2026-11-01", fake.started[0]["startedAt"])
	}
	if finishedAt, _ := fake.finished[0]["finishedAt"].(string); finishedAt != "2026-12-20" {
		t.Errorf("FinishBookProgress finishedAt = %v, want 2026-12-20", fake.finished[0]["finishedAt"])
	}
}

// every identifier kind must match the right prefetched row: edition
// and book id are preferred (edition first when both are present), and
// the legacy hardcover slug is the fallback - all matched from one
// batched lookup for the whole run
func TestHardcoverTargetMatchByIdentifier(t *testing.T) {
	tests := []struct {
		name        string
		book        source.Book
		wantOutcome Outcome
	}{
		// local == the remote progress of the row the identifiers
		// should match (30 by edition, 40 by book id, 50 by slug)
		{
			name:        "edition id only",
			book:        source.Book{HardcoverEditionID: pointer("7")},
			wantOutcome: OutcomeUpToDate,
		},
		{
			name:        "book id only",
			book:        source.Book{HardcoverBookID: pointer("42")},
			wantOutcome: OutcomeUpToDate,
		},
		{
			name:        "slug fallback",
			book:        source.Book{HardcoverSlug: pointer("the-hobbit")},
			wantOutcome: OutcomeUpToDate,
		},
		{
			name:        "edition id and book id",
			book:        source.Book{HardcoverBookID: pointer("42"), HardcoverEditionID: pointer("7")},
			wantOutcome: OutcomeUpToDate,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			book := tt.book
			book.BookName = "The Hobbit"
			// local == the remote progress of the row the identifiers
			// must match, so only the right row reads as up to date
			local := 50.0 // the slug row
			if book.HardcoverEditionID != nil {
				local = 30
			} else if book.HardcoverBookID != nil {
				local = 40
			}
			book.ProgressPercent = &local

			fake := &fakeGraphQL{}
			target := hardcoverTargetWithFake(t, fake, false)
			prepareHardcover(t, target, source.BookContext{Current: book})

			outcome, err := target.UpdateReadStatus(source.BookContext{Current: book})
			if err != nil {
				t.Fatalf("UpdateReadStatus() error: %v", err)
			}
			if outcome != tt.wantOutcome {
				t.Errorf("UpdateReadStatus() outcome = %v, want %v", outcome, tt.wantOutcome)
			}
			if len(fake.lookups) != 1 {
				t.Errorf("expected the whole run to use 1 batched lookup, got %d", len(fake.lookups))
			}
		})
	}
}
