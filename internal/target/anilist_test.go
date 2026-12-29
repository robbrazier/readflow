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

// a fake Anilist GraphQL server that serves a configurable media page
// and records the variables of any SaveMediaListEntry mutation
type fakeAnilist struct {
	// the media list Page.media returns (one entry unless testing paging)
	media []map[string]any

	mu        sync.Mutex
	saved     int
	lookups   int
	status    string
	variables map[string]any
}

func (f *fakeAnilist) handler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.Contains(body.Query, "GetMediaByIds"):
		f.mu.Lock()
		f.lookups++
		media := f.media
		f.mu.Unlock()
		// honor the requested page, so the paging loop terminates
		if page, ok := body.Variables["page"].(float64); ok && len(media) > anilistPerPage {
			start := (int(page) - 1) * anilistPerPage
			if start > len(media) {
				start = len(media)
			}
			end := start + anilistPerPage
			if end > len(media) {
				end = len(media)
			}
			media = media[start:end]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"Page": map[string]any{"media": media},
			},
		})
	case strings.Contains(body.Query, "SaveMediaListEntry"):
		f.mu.Lock()
		f.saved++
		f.status, _ = body.Variables["status"].(string)
		f.variables = body.Variables
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"SaveMediaListEntry": map[string]any{
					"id":              1,
					"mediaId":         0,
					"progress":        0,
					"progressVolumes": 0,
					"status":          "CURRENT",
				},
			},
		})
	default:
		_, _ = w.Write([]byte(`{"data": {}}`))
	}
}

func anilistTarget(t *testing.T, media map[string]any) (*AnilistTarget, *fakeAnilist) {
	return anilistTargetWithMedia(t, []map[string]any{media})
}

func anilistTargetWithMedia(t *testing.T, media []map[string]any) (*AnilistTarget, *fakeAnilist) {
	t.Helper()
	fake := &fakeAnilist{media: media}
	server := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(server.Close)

	target := NewAnilistTarget(context.Background(), false).(*AnilistTarget)
	target.ApiUrl = server.URL
	return target, fake
}

// prepare runs the batched prefetch a real sync does before the
// per-book pass
func anilistPrepare(t *testing.T, target *AnilistTarget, book source.BookContext) {
	t.Helper()
	if err := target.Prepare([]source.BookContext{book}); err != nil {
		t.Fatalf("Prepare() error: %v", err)
	}
}

func mangaVolume(volume float64, chapters int) source.BookContext {
	return source.BookContext{Current: source.Book{
		BookName:        "My Dress-Up Darling 6",
		AnilistID:       func(s string) *string { return &s }("12345"),
		SeriesID:        func(i int) *int { return &i }(1),
		BookSeriesIndex: func(f float64) *int { i := int(f); return &i }(volume),
		ChapterCount:    &chapters,
		ProgressPercent: func(f float64) *float64 { return &f }(100.0),
	}}
}

// a series where the user paused at volume 5 / chapter 45
func pausedMedia(volumes, chapters int) map[string]any {
	return map[string]any{
		"id":       12345,
		"volumes":  volumes,
		"chapters": chapters,
		"mediaListEntry": map[string]any{
			"progressVolumes": 5,
			"progress":        45,
			"status":          "PAUSED",
		},
		"title": map[string]any{"userPreferred": "My Dress-Up Darling"},
	}
}

func TestAnilistTargetPausedMovesToReading(t *testing.T) {
	// the local volume (6) and chapter count (180) are ahead of the
	// paused entry (volume 5, chapter 45), so progress gets pushed and
	// the entry must move to reading
	target, fake := anilistTarget(t, pausedMedia(15, 1100))
	book := mangaVolume(6, 180)
	anilistPrepare(t, target, book)
	outcome, err := target.UpdateReadStatus(book)
	if err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	if outcome != OutcomeUpdated {
		t.Errorf("expected the paused entry to be updated, got %v", outcome)
	}
	if fake.saved != 1 {
		t.Fatalf("expected 1 SaveMediaListEntry mutation, got %d", fake.saved)
	}
	if fake.status != "CURRENT" {
		t.Errorf("expected the paused entry to move to CURRENT, got %q", fake.status)
	}
}

func TestAnilistTargetPausedAndFinishedBecomesCompleted(t *testing.T) {
	// the estimated chapter count matches the media's total, so finishing
	// wins over moving the paused entry to reading
	target, fake := anilistTarget(t, pausedMedia(15, 180))
	book := mangaVolume(6, 180)
	anilistPrepare(t, target, book)
	outcome, err := target.UpdateReadStatus(book)
	if err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	if outcome != OutcomeUpdated {
		t.Errorf("expected the paused entry to be updated, got %v", outcome)
	}
	if fake.status != "COMPLETED" {
		t.Errorf("expected the finished book to be COMPLETED, got %q", fake.status)
	}
}

func TestAnilistTargetMissingEntryStartsReading(t *testing.T) {
	// no list entry at all: zero values, so local progress pushes
	// the entry into reading
	media := pausedMedia(15, 1100)
	media["mediaListEntry"] = nil

	target, fake := anilistTarget(t, media)
	book := mangaVolume(6, 180)
	anilistPrepare(t, target, book)
	outcome, err := target.UpdateReadStatus(book)
	if err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	if outcome != OutcomeUpdated {
		t.Errorf("expected the new entry to be updated, got %v", outcome)
	}
	if fake.status != "CURRENT" {
		t.Errorf("expected a new entry to be CURRENT, got %q", fake.status)
	}
}

func TestAnilistTargetUpToDatePausedLeftAlone(t *testing.T) {
	// a paused entry with nothing to push keeps its status -
	// readflow doesn't revive entries it has no progress for
	media := pausedMedia(15, 1100)
	entry := media["mediaListEntry"].(map[string]any)
	entry["progressVolumes"] = 6
	entry["progress"] = 180

	target, fake := anilistTarget(t, media)
	book := mangaVolume(6, 180)
	anilistPrepare(t, target, book)
	outcome, err := target.UpdateReadStatus(book)
	if err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	if outcome != OutcomeUpToDate {
		t.Errorf("expected the up-to-date entry to be skipped, got %v", outcome)
	}
	if fake.saved != 0 {
		t.Errorf("expected no mutation for an up-to-date entry, got %d", fake.saved)
	}
}

// an entry that doesn't exist on Anilist yet starts on the day the
// source says reading began
func TestAnilistTargetNewEntryUsesSourceStartedTime(t *testing.T) {
	media := pausedMedia(15, 1100)
	media["mediaListEntry"] = nil

	book := mangaVolume(6, 180)
	book.Current.StartedAt = source.Time{Time: time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)}

	target, fake := anilistTarget(t, media)
	anilistPrepare(t, target, book)
	if _, err := target.UpdateReadStatus(book); err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	startedAt, ok := fake.variables["startedAt"].(map[string]any)
	if !ok {
		t.Fatalf("expected startedAt to be sent, got %v", fake.variables["startedAt"])
	}
	if startedAt["year"] != float64(2026) || startedAt["month"] != float64(12) || startedAt["day"] != float64(1) {
		t.Errorf("startedAt = %v, want 2026-12-01", startedAt)
	}
	if completedAt := fake.variables["completedAt"]; completedAt != nil {
		t.Errorf("completedAt = %v, want null for a still-reading entry", completedAt)
	}
}

// finishing records the source's finished time, and an entry that
// already existed keeps its own started date
func TestAnilistTargetFinishUsesSourceFinishedTime(t *testing.T) {
	book := mangaVolume(6, 180)
	book.Current.StartedAt = source.Time{Time: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
	book.Current.FinishedAt = source.Time{Time: time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)}

	target, fake := anilistTarget(t, pausedMedia(15, 180))
	anilistPrepare(t, target, book)
	if _, err := target.UpdateReadStatus(book); err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	completedAt, ok := fake.variables["completedAt"].(map[string]any)
	if !ok {
		t.Fatalf("expected completedAt to be sent, got %v", fake.variables["completedAt"])
	}
	if completedAt["year"] != float64(2026) || completedAt["month"] != float64(12) || completedAt["day"] != float64(20) {
		t.Errorf("completedAt = %v, want 2026-12-20", completedAt)
	}
	if startedAt := fake.variables["startedAt"]; startedAt != nil {
		t.Errorf("startedAt = %v, want null for an entry that already existed", startedAt)
	}
}

// when the source knows no times (the CWA API source), no dates are
// sent and Anilist's own stay untouched
func TestAnilistTargetWithoutSourceTimesSendsNoDates(t *testing.T) {
	target, fake := anilistTarget(t, pausedMedia(15, 180))
	book := mangaVolume(6, 180)
	anilistPrepare(t, target, book)
	if _, err := target.UpdateReadStatus(book); err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	if startedAt := fake.variables["startedAt"]; startedAt != nil {
		t.Errorf("startedAt = %v, want null", startedAt)
	}
	if completedAt := fake.variables["completedAt"]; completedAt != nil {
		t.Errorf("completedAt = %v, want null", completedAt)
	}
}

// quiet hides the "Up to date" lines but not the outcome
func TestAnilistTargetQuiet(t *testing.T) {
	var output bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&output)
	t.Cleanup(func() { log.Logger = previous })

	media := pausedMedia(15, 1100)
	entry := media["mediaListEntry"].(map[string]any)
	entry["progressVolumes"] = 6
	entry["progress"] = 180

	target, _ := anilistTarget(t, media)
	target.SetQuiet(true)
	book := mangaVolume(6, 180)
	anilistPrepare(t, target, book)

	outcome, err := target.UpdateReadStatus(book)
	if err != nil {
		t.Fatalf("UpdateReadStatus() error: %v", err)
	}
	if outcome != OutcomeUpToDate {
		t.Errorf("expected the up-to-date outcome, got %v", outcome)
	}
	if strings.Contains(output.String(), "Up to date") {
		t.Errorf("expected quiet to hide the up-to-date line, got: %s", output.String())
	}
}

// the prefetch pages through the media query 50 ids at a time
func TestAnilistTargetPreparePages(t *testing.T) {
	media := []map[string]any{}
	for i := 0; i < anilistPerPage+1; i++ {
		entry := pausedMedia(15, 1100)
		entry["id"] = i
		media = append(media, entry)
	}

	target, fake := anilistTargetWithMedia(t, media)
	book := mangaVolume(6, 180)
	anilistPrepare(t, target, book)
	if fake.lookups != 2 {
		t.Errorf("expected 2 paged lookups for %d media, got %d", anilistPerPage+1, fake.lookups)
	}
}
