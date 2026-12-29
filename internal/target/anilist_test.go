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

// a fake Anilist GraphQL server that serves a configurable media entry
// and records the variables of any SaveMediaListEntry mutation
type fakeAnilist struct {
	media map[string]any

	mu     sync.Mutex
	saved  int
	status string
}

func (f *fakeAnilist) handler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.Contains(body.Query, "GetUserMediaById"):
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"Media": f.media},
		})
	case strings.Contains(body.Query, "SaveMediaListEntry"):
		f.mu.Lock()
		f.saved++
		f.status, _ = body.Variables["status"].(string)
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
	t.Helper()
	fake := &fakeAnilist{media: media}
	server := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(server.Close)

	target := NewAnilistTarget(context.Background(), false).(*AnilistTarget)
	target.ApiUrl = server.URL
	return target, fake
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
	outcome, err := target.UpdateReadStatus(mangaVolume(6, 180))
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
	outcome, err := target.UpdateReadStatus(mangaVolume(6, 180))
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
	outcome, err := target.UpdateReadStatus(mangaVolume(6, 180))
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
	outcome, err := target.UpdateReadStatus(mangaVolume(6, 180))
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
