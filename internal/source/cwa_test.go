package source

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"
)

const testSessionCookie = "readflow-session"

func newCWATestSource(t *testing.T, mux *http.ServeMux) *cwaSource {
	t.Helper()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return &cwaSource{
		log:          zerolog.Nop(),
		syncDays:     7,
		baseURL:      server.URL,
		username:     "user",
		password:     "pass",
		chapterLabel: "chapters",
		details:      map[int]*cwaBookDetail{},
		seriesLists:  map[int][]cwaBookListItem{},
	}
}

// addAuth wires up the /auth/csrf and /auth/login endpoints of the fake server,
// and counts logins so tests can assert the cookie jar keeps the session alive
func addAuth(t *testing.T, mux *http.ServeMux) *sync.Map {
	t.Helper()
	logins := &sync.Map{} // username -> count, keyed by anything; only the total matters
	var mu sync.Mutex
	total := 0

	mux.HandleFunc("GET /api/v1/auth/csrf", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"csrf_token": "test-token"})
	})
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-CSRFToken") != "test-token" {
			t.Errorf("login request did not carry the csrf token")
		}
		var credentials map[string]string
		_ = json.NewDecoder(r.Body).Decode(&credentials)
		if credentials["username"] != "user" || credentials["password"] != "pass" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{"code": "invalid_credentials", "message": "Wrong username or password"},
			})
			return
		}
		mu.Lock()
		total++
		mu.Unlock()
		// like a Flask session cookie, the cookie needs an explicit path,
		// or the jar only sends it back to /api/v1/auth
		http.SetCookie(w, &http.Cookie{Name: testSessionCookie, Value: "session-value", Path: "/"})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "name": "user"})
	})
	logins.Store("total", &total)
	return logins
}

func loginCount(logins *sync.Map) int {
	value, _ := logins.Load("total")
	return *(value.(*int))
}

func requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(testSessionCookie)
		if err != nil || cookie.Value != "session-value" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func writePage(w http.ResponseWriter, items []cwaBookListItem, pages int) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(cwaPage[cwaBookListItem]{
		Items:   items,
		Page:    1,
		PerPage: cwaPerPage,
		Total:   len(items),
		Pages:   pages,
	})
}

func TestCWASourceGetRecentReads(t *testing.T) {
	mux := http.NewServeMux()
	logins := addAuth(t, mux)

	booksRequests := 0
	detailRequests := &sync.Map{} // book id -> count
	seriesRequests := 0

	mux.HandleFunc("GET /api/v1/books", requireSession(func(w http.ResponseWriter, r *http.Request) {
		booksRequests++
		if got := r.URL.Query().Get("per_page"); got != "200" {
			t.Errorf("expected per_page 200 (the limit for a 14 day window), got %q", got)
		}
		// sorted by last read: three books the user has been reading
		// (two of them from the same series), then books they never
		// opened, and one they opened by accident (a sliver of
		// progress, but still unread)
		writePage(w, []cwaBookListItem{
			{ID: 12, Title: "Attack on Titan 3", Series: pointer("Attack on Titan"), SeriesID: pointer(5),
				SeriesIndex: pointer(3.0), ReadStatus: cwaStatusInProgress, Progress: pointer(42.5)},
			{ID: 11, Title: "Attack on Titan 2", Series: pointer("Attack on Titan"), SeriesID: pointer(5),
				SeriesIndex: pointer(2.0), ReadStatus: cwaStatusInProgress, Progress: pointer(50.0)},
			{ID: 13, Title: "The Hobbit", ReadStatus: cwaStatusFinished},
			{ID: 20, Title: "Never opened", ReadStatus: cwaStatusUnread},
			{ID: 21, Title: "Gleanings", ReadStatus: cwaStatusUnread, Progress: pointer(0.1)},
		}, 1)
	}))
	mux.HandleFunc("GET /api/v1/books/{id}", requireSession(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("id"))
		count, _ := detailRequests.LoadOrStore(id, new(int))
		*(count.(*int))++

		w.Header().Set("Content-Type", "application/json")
		switch id {
		case 12:
			_ = json.NewEncoder(w).Encode(cwaBookDetail{
				cwaBookListItem: cwaBookListItem{ID: 12, Title: "Attack on Titan 3",
					SeriesID: pointer(5), SeriesIndex: pointer(3.0),
					ReadStatus: cwaStatusInProgress, Progress: pointer(42.5)},
				Series: &cwaSeries{ID: 5, Name: "Attack on Titan"},
				Identifiers: []cwaIdentifier{
					{Type: "isbn", Val: "978-0316396946"},
					{Type: "anilist", Val: "53390"},
					{Type: "hardcover-id", Val: "123456"},
					{Type: "hardcover-edition", Val: "78901"},
				},
				CustomColumns: []cwaCustomColumn{{
					ID: 1, Label: "chapters", Name: "Chapters", Datatype: "int",
					Values: []cwaColumnValue{{Value: 174}},
				}},
			})
		case 13:
			_ = json.NewEncoder(w).Encode(cwaBookDetail{
				cwaBookListItem: cwaBookListItem{ID: 13, Title: "The Hobbit", ReadStatus: cwaStatusFinished},
				Identifiers: []cwaIdentifier{
					{Type: "isbn", Val: "978-0618260300"},
					// calibre-web-automated writes hardcover-slug; the
					// legacy hardcover slug loses to it when both exist
					{Type: "hardcover", Val: "the-hobbit"},
					{Type: "hardcover-slug", Val: "the-hobbit-cwa"},
				},
			})
		default:
			// previous books in the series only need their chapter count
			chapters := map[int]any{10: "166", 11: 168}
			_ = json.NewEncoder(w).Encode(cwaBookDetail{
				cwaBookListItem: cwaBookListItem{ID: id, Title: fmt.Sprintf("Attack on Titan %d", id-9),
					SeriesID: pointer(5), SeriesIndex: pointer(float64(id - 9))},
				Series: &cwaSeries{ID: 5, Name: "Attack on Titan"},
				CustomColumns: []cwaCustomColumn{{
					ID: 1, Label: "chapters", Name: "Chapters", Datatype: "int",
					Values: []cwaColumnValue{{Value: chapters[id]}},
				}},
			})
		}
	}))
	mux.HandleFunc("GET /api/v1/browse/series/5/books", requireSession(func(w http.ResponseWriter, _ *http.Request) {
		seriesRequests++
		writePage(w, []cwaBookListItem{
			{ID: 10, Title: "Attack on Titan 1", Series: pointer("Attack on Titan"), SeriesID: pointer(5),
				SeriesIndex: pointer(1.0), ReadStatus: cwaStatusFinished},
			{ID: 11, Title: "Attack on Titan 2", Series: pointer("Attack on Titan"), SeriesID: pointer(5),
				SeriesIndex: pointer(2.0), ReadStatus: cwaStatusFinished},
			{ID: 12, Title: "Attack on Titan 3", Series: pointer("Attack on Titan"), SeriesID: pointer(5),
				SeriesIndex: pointer(3.0), ReadStatus: cwaStatusInProgress},
		}, 1)
	}))

	source := newCWATestSource(t, mux)
	// two weeks of history = a two-page budget, so the early-stop gets exercised
	source.syncDays = 14
	recent, err := source.GetRecentReads()
	if err != nil {
		t.Fatalf("GetRecentReads() error: %v", err)
	}

	if got := loginCount(logins); got != 1 {
		t.Errorf("expected exactly one login, got %d", got)
	}
	// one page holds the whole window, so only a single list request
	if booksRequests != 1 {
		t.Errorf("expected 1 books list request, got %d", booksRequests)
	}
	// two candidates share the series, so its book list is only fetched once
	if seriesRequests != 1 {
		t.Errorf("expected 1 series list request, got %d", seriesRequests)
	}

	if len(recent) != 3 {
		t.Fatalf("expected 3 recent reads, got %d", len(recent))
	}
	// unread books are out entirely, progress or not: an accidentally
	// opened book reports a sliver of progress it shouldn't be synced
	for _, context := range recent {
		if context.Current.BookName == "Gleanings" || context.Current.BookName == "Never opened" {
			t.Errorf("expected the unread book %q to be excluded", context.Current.BookName)
		}
	}

	current := recent[0].Current
	if current.BookID != 12 || current.BookName != "Attack on Titan 3" {
		t.Errorf("unexpected current book: %+v", current)
	}
	if current.SeriesID == nil || *current.SeriesID != 5 {
		t.Errorf("expected series id 5, got %v", current.SeriesID)
	}
	if current.BookSeriesIndex == nil || *current.BookSeriesIndex != 3 {
		t.Errorf("expected series index 3, got %v", current.BookSeriesIndex)
	}
	if current.ReadStatus != 2 {
		t.Errorf("expected in_progress (2), got %d", current.ReadStatus)
	}
	if current.ProgressPercent == nil || *current.ProgressPercent != 42.5 {
		t.Errorf("expected progress 42.5, got %v", current.ProgressPercent)
	}
	if current.AnilistID == nil || *current.AnilistID != "53390" {
		t.Errorf("expected anilist id 53390, got %v", current.AnilistID)
	}
	if current.HardcoverBookID == nil || *current.HardcoverBookID != "123456" {
		t.Errorf("expected hardcover book id 123456, got %v", current.HardcoverBookID)
	}
	if current.HardcoverEditionID == nil || *current.HardcoverEditionID != "78901" {
		t.Errorf("expected hardcover edition id 78901, got %v", current.HardcoverEditionID)
	}
	if current.ISBN == nil || *current.ISBN != "978-0316396946" {
		t.Errorf("expected isbn, got %v", current.ISBN)
	}
	if current.ChapterCount == nil || *current.ChapterCount != 174 {
		t.Errorf("expected 174 chapters, got %v", current.ChapterCount)
	}

	if len(recent[0].Previous) != 2 {
		t.Fatalf("expected 2 previous books, got %d", len(recent[0].Previous))
	}
	first, second := recent[0].Previous[0], recent[0].Previous[1]
	if first.BookID != 10 || second.BookID != 11 {
		t.Errorf("expected previous books 10 and 11, got %d and %d", first.BookID, second.BookID)
	}
	// one chapter count arrives as a string, the other as a number
	if first.ChapterCount == nil || *first.ChapterCount != 166 {
		t.Errorf("expected 166 chapters for book 10, got %v", first.ChapterCount)
	}
	if second.ChapterCount == nil || *second.ChapterCount != 168 {
		t.Errorf("expected 168 chapters for book 11, got %v", second.ChapterCount)
	}

	// the second series candidate reuses the cached details: its only
	// previous book (10) was already fetched for the first candidate
	reused := recent[1].Current
	if reused.BookID != 11 || reused.ReadStatus != 2 {
		t.Errorf("unexpected second series book: %+v", reused)
	}
	if reused.ChapterCount == nil || *reused.ChapterCount != 168 {
		t.Errorf("expected 168 chapters for book 11, got %v", reused.ChapterCount)
	}
	if len(recent[1].Previous) != 1 || recent[1].Previous[0].BookID != 10 {
		t.Errorf("expected previous book 10 for the second series candidate")
	}
	if count := recent[1].Previous[0].ChapterCount; count == nil || *count != 166 {
		t.Errorf("expected cached 166 chapters for book 10, got %v", count)
	}

	hobbit := recent[2].Current
	if hobbit.BookID != 13 || hobbit.ReadStatus != 1 {
		t.Errorf("unexpected finished book: %+v", hobbit)
	}
	if hobbit.SeriesID != nil || len(recent[2].Previous) != 0 {
		t.Errorf("expected no series context for The Hobbit")
	}
	if hobbit.HardcoverSlug == nil || *hobbit.HardcoverSlug != "the-hobbit-cwa" {
		t.Errorf("expected the hardcover-slug identifier to win, got %v", hobbit.HardcoverSlug)
	}
	if hobbit.ChapterCount != nil {
		t.Errorf("expected no chapter count for The Hobbit, got %v", hobbit.ChapterCount)
	}

	for _, id := range []int{10, 11, 12, 13} {
		value, _ := detailRequests.Load(id)
		if got := *(value.(*int)); got != 1 {
			t.Errorf("expected exactly one detail request for book %d, got %d", id, got)
		}
	}
}

func TestCWASourceGetRecentReadsSessionExpiry(t *testing.T) {
	mux := http.NewServeMux()
	logins := addAuth(t, mux)

	var expired bool
	mux.HandleFunc("GET /api/v1/books", requireSession(func(w http.ResponseWriter, r *http.Request) {
		// the first call answers 401 as if the session had expired
		// server-side, then behaves normally after the re-login
		if !expired {
			expired = true
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writePage(w, []cwaBookListItem{
			{ID: 13, Title: "The Hobbit", ReadStatus: cwaStatusFinished, Progress: pointer(100.0)},
		}, 1)
	}))
	mux.HandleFunc("GET /api/v1/books/{id}", requireSession(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cwaBookDetail{
			cwaBookListItem: cwaBookListItem{ID: 13, Title: "The Hobbit", ReadStatus: cwaStatusFinished},
		})
	}))

	source := newCWATestSource(t, mux)
	recent, err := source.GetRecentReads()
	if err != nil {
		t.Fatalf("GetRecentReads() error: %v", err)
	}
	if got := loginCount(logins); got != 2 {
		t.Errorf("expected a re-login after the session expired, got %d logins", got)
	}
	if len(recent) != 1 {
		t.Fatalf("expected 1 recent read after retry, got %d", len(recent))
	}
}

func TestCWASourceLoginFailure(t *testing.T) {
	mux := http.NewServeMux()
	addAuth(t, mux)

	source := newCWATestSource(t, mux)
	source.password = "wrong"

	_, err := source.GetRecentReads()
	if err == nil {
		t.Fatal("expected an error for bad credentials")
	}
	if want := "Wrong username or password"; !strings.Contains(err.Error(), want) {
		t.Errorf("expected error to contain %q, got %q", want, err.Error())
	}
}

func TestCWASourceLimit(t *testing.T) {
	source := &cwaSource{}
	tests := map[int]int{
		1:   25,  // minimum slice
		7:   175, // 25 per day
		8:   200, // capped at the API page size
		30:  200,
		365: 200, // capped
	}
	for days, want := range tests {
		source.syncDays = days
		if got := source.limit(); got != want {
			t.Errorf("limit(days=%d) = %d, want %d", days, got, want)
		}
	}
}

func TestCWAReadStatus(t *testing.T) {
	tests := map[string]int{
		cwaStatusUnread:     0,
		cwaStatusFinished:   1,
		cwaStatusInProgress: 2,
		"":                  0,
		"unexpected":        0,
	}
	for status, want := range tests {
		if got := cwaReadStatus(status); got != want {
			t.Errorf("cwaReadStatus(%q) = %d, want %d", status, got, want)
		}
	}
}

func pointer[T any](value T) *T {
	return &value
}
