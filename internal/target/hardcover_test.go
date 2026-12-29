package target

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RobBrazier/readflow/internal/source"
)

// a fake GraphQL server that answers the lookup queries with a known
// reading state, records which query and variables each request used,
// and counts how many mutation calls arrive
type fakeGraphQL struct {
	mu             sync.Mutex
	mutations      int
	privacy        *int
	privacyQueries int
	lookups        []string // operation names of the user_books lookups
	emptyBooks     bool     // serve no user_books, like a book not on the account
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
	case strings.Contains(body.Query, "GetUserBookBy"):
		f.mu.Lock()
		f.lookups = append(f.lookups, body.Query)
		userBooks := []map[string]any{{
			"status_id": 2, // in progress
			"book_id":   42,
			"book":      map[string]any{"id": 42, "slug": "the-hobbit", "title": "The Hobbit"},
			"edition":   map[string]any{"id": 7, "pages": 100},
			"user_book_reads": []map[string]any{{
				"id":       9,
				"progress": 50,
				"edition":  map[string]any{"id": 7, "pages": 100},
			}},
		}}
		if f.emptyBooks {
			userBooks = nil
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"me": []map[string]any{{
					"user_books": userBooks,
				}},
			},
		})
	case strings.Contains(body.Query, "mutation"):
		f.mu.Lock()
		f.mutations++
		// ChangeBookStatus creates the book, and must carry the
		// account's privacy setting with it
		if strings.Contains(body.Query, "ChangeBookStatus") {
			if privacy, ok := body.Variables["privacySettingId"].(float64); ok {
				id := int(privacy)
				f.privacy = &id
			}
		}
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"data": {}}`))
	default:
		_, _ = w.Write([]byte(`{"data": {}}`))
	}
}

func hardcoverTarget(t *testing.T, dryRun bool) (*HardcoverTarget, *fakeGraphQL) {
	t.Helper()
	fake := &fakeGraphQL{}
	server := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(server.Close)

	target := NewHardcoverTarget(context.Background(), dryRun).(*HardcoverTarget)
	target.ApiUrl = server.URL
	return target, fake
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

// a book with hardcover identifiers that isn't on the account is
// skipped with a warning, not failed
func TestHardcoverTargetNotTracked(t *testing.T) {
	fake := &fakeGraphQL{emptyBooks: true}
	server := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(server.Close)

	target := NewHardcoverTarget(context.Background(), false).(*HardcoverTarget)
	target.ApiUrl = server.URL

	outcome, err := target.UpdateReadStatus(testBook(80.0))
	if err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	if outcome != OutcomeSkipped {
		t.Errorf("expected the untracked book to be skipped, got %v", outcome)
	}
	if fake.mutations != 0 {
		t.Errorf("expected no mutations for an untracked book, got %d", fake.mutations)
	}
}

// whichever identifiers a book carries decide which lookup query runs:
// edition and book id when both are present, edition or book id alone,
// and the legacy hardcover slug as the fallback
func TestHardcoverTargetLookupByIdentifier(t *testing.T) {
	tests := []struct {
		name       string
		book       source.Book
		wantLookup string
	}{
		{
			name:       "slug fallback",
			book:       source.Book{HardcoverSlug: pointer("the-hobbit")},
			wantLookup: "GetUserBookBySlug",
		},
		{
			name:       "book id only",
			book:       source.Book{HardcoverBookID: pointer("42")},
			wantLookup: "GetUserBookByBookId",
		},
		{
			name:       "edition id only",
			book:       source.Book{HardcoverEditionID: pointer("7")},
			wantLookup: "GetUserBookByEdition",
		},
		{
			name:       "book id and edition id",
			book:       source.Book{HardcoverBookID: pointer("42"), HardcoverEditionID: pointer("7")},
			wantLookup: "GetUserBookByEditionAndBookId",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, fake := hardcoverTarget(t, false)

			book := tt.book
			book.BookName = "The Hobbit"
			book.ProgressPercent = func(f float64) *float64 { return &f }(80.0)

			if _, err := target.UpdateReadStatus(source.BookContext{Current: book}); err != nil {
				t.Fatalf("UpdateReadStatus() error: %v", err)
			}
			if len(fake.lookups) != 1 {
				t.Fatalf("expected 1 lookup, got %d", len(fake.lookups))
			}
			if !strings.Contains(fake.lookups[0], tt.wantLookup) {
				t.Errorf("expected lookup %s, got %s", tt.wantLookup, fake.lookups[0])
			}
		})
	}
}
