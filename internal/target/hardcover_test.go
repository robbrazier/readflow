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

// a fake GraphQL server that answers the read query with a known
// reading state, records the privacy setting the mutations carry,
// and counts how many mutation and privacy queries arrive
type fakeGraphQL struct {
	mu             sync.Mutex
	mutations      int
	privacy        *int
	privacyQueries int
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
	case strings.Contains(body.Query, "GetUserBooksBySlug"):
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"me": []map[string]any{{
					"user_books": []map[string]any{{
						"status_id": 2, // in progress
						"book_id":   42,
						"book":      map[string]any{"slug": "the-hobbit", "title": "The Hobbit"},
						"edition":   map[string]any{"id": 7, "pages": 100},
						"user_book_reads": []map[string]any{{
							"id":       9,
							"progress": 50,
							"edition":  map[string]any{"id": 7, "pages": 100},
						}},
					}},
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

func testBook(progress float64) source.BookContext {
	return source.BookContext{Current: source.Book{
		BookName:        "The Hobbit",
		HardcoverID:     func(s string) *string { return &s }("the-hobbit"),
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
		wantUpdated   bool
	}{
		{"up to date", 50.0, 0, false},
		{"stale progress", 80.0, 0, true},
		{"finished", 100.0, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, fake := hardcoverTarget(t, true)
			updated, err := target.UpdateReadStatus(testBook(tt.localPercent))
			if err != nil {
				t.Fatalf("UpdateReadStatus() error: %v", err)
			}
			if updated != tt.wantUpdated {
				t.Errorf("UpdateReadStatus() updated = %v, want %v", updated, tt.wantUpdated)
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
		wantUpdated   bool
	}{
		// already up to date: the read query happens, but no mutation
		{"up to date", 50.0, 0, false},
		// stale progress: one UpdateBookProgress (the status already matches)
		{"stale progress", 80.0, 1, true},
		// finishing: FinishBookProgress plus ChangeBookStatus
		{"finished", 100.0, 2, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, fake := hardcoverTarget(t, false)
			updated, err := target.UpdateReadStatus(testBook(tt.localPercent))
			if err != nil {
				t.Fatalf("UpdateReadStatus() error: %v", err)
			}
			if updated != tt.wantUpdated {
				t.Errorf("UpdateReadStatus() updated = %v, want %v", updated, tt.wantUpdated)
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
