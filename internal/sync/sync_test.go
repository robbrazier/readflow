package sync

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/RobBrazier/readflow/internal/source"
	"github.com/RobBrazier/readflow/internal/target"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

type fakeSource struct {
	reads []source.BookContext
}

func (f *fakeSource) Init() error { return nil }

func (f *fakeSource) GetRecentReads() ([]source.BookContext, error) {
	return f.reads, nil
}

type fakeTarget struct {
	name     string
	eligible bool
	// per-call outcomes in order; calls beyond the list report updated
	results  []fakeOutcome
	calls    int
	prepared int
	// when set, Prepare returns this error
	prepareErr error
}

type fakeOutcome struct {
	outcome target.Outcome
	err     error
}

func (f *fakeTarget) GetName() string { return f.name }
func (f *fakeTarget) ShouldProcess(book source.BookContext) bool {
	// books named "Ineligible" fail the identifier check, like the
	// real targets do when an anilist/hardcover id is missing
	return f.eligible && book.Current.BookName != "Ineligible"
}
func (f *fakeTarget) Prepare(books []source.BookContext) error {
	f.prepared = len(books)
	return f.prepareErr
}
func (f *fakeTarget) UpdateReadStatus(source.BookContext) (target.Outcome, error) {
	f.calls++
	if f.calls <= len(f.results) {
		return f.results[f.calls-1].outcome, f.results[f.calls-1].err
	}
	return target.OutcomeUpdated, nil
}

func pointer[T any](value T) *T { return &value }

func TestSyncActionProcessesEligibleBooks(t *testing.T) {
	reads := []source.BookContext{
		{Current: source.Book{
			BookName:        "The Hobbit",
			HardcoverSlug:   pointer("the-hobbit"),
			ProgressPercent: pointer(100.0),
		}},
		{Current: source.Book{
			BookName:        "Attack on Titan 3",
			AnilistID:       pointer("53390"),
			ReadStatus:      2,
			ProgressPercent: pointer(42.5),
		}},
	}

	fake := &fakeTarget{name: "fake", eligible: true}
	targets := []target.SyncTarget{fake}

	// dry-run still hands every eligible book to the target, which
	// fetches its own state and decides what it would change
	action := NewSyncAction(&fakeSource{reads: reads}, targets, true)
	if err := action.Sync(); err != nil {
		t.Fatalf("Sync() error: %v", err)
	}
	if fake.calls != len(reads) {
		t.Errorf("expected %d books handed to the target in dry-run mode, got %d", len(reads), fake.calls)
	}

	fake.calls = 0
	action = NewSyncAction(&fakeSource{reads: reads}, targets, false)
	if err := action.Sync(); err != nil {
		t.Fatalf("Sync() error: %v", err)
	}
	if fake.calls != len(reads) {
		t.Errorf("expected %d books handed to the target, got %d", len(reads), fake.calls)
	}
}

func TestSyncActionSummary(t *testing.T) {
	reads := []source.BookContext{
		{Current: source.Book{BookName: "Updated"}},
		{Current: source.Book{BookName: "UpToDate"}},
		{Current: source.Book{BookName: "Failing"}},
		{Current: source.Book{BookName: "Ineligible"}},
	}

	var output bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&output)
	t.Cleanup(func() { log.Logger = previous })

	fake := &fakeTarget{
		name:     "fake",
		eligible: true,
		results: []fakeOutcome{
			{outcome: target.OutcomeUpdated},
			{outcome: target.OutcomeUpToDate},
			{outcome: target.OutcomeSkipped, err: errors.New("boom")},
		},
	}

	action := NewSyncAction(&fakeSource{reads: reads}, []target.SyncTarget{fake}, false)
	if err := action.Sync(); err != nil {
		t.Fatalf("Sync() error: %v", err)
	}

	summary := &bytes.Buffer{}
	for _, line := range strings.Split(output.String(), "\n") {
		if strings.Contains(line, "Sync summary") {
			summary.WriteString(line)
		}
	}
	want := []string{
		`"target":"fake"`,
		`"books":4`,
		`"updated":1`,
		`"upToDate":1`,
		`"failed":1`,
		`"skipped":1`,
		`"dryRun":false`,
	}
	for _, field := range want {
		if !strings.Contains(summary.String(), field) {
			t.Errorf("expected summary to contain %s, got: %s", field, summary.String())
		}
	}
}

func TestSyncActionSkipsIneligibleBooks(t *testing.T) {
	reads := []source.BookContext{
		{Current: source.Book{BookName: "No identifiers"}}, // ShouldProcess would be false
	}

	fake := &fakeTarget{name: "fake", eligible: false}
	targets := []target.SyncTarget{fake}

	action := NewSyncAction(&fakeSource{reads: reads}, targets, false)
	if err := action.Sync(); err != nil {
		t.Fatalf("Sync() error: %v", err)
	}
	if fake.calls != 0 {
		t.Errorf("expected no target updates for ineligible books, got %d", fake.calls)
	}
	if fake.prepared != 0 {
		t.Errorf("expected no prefetch for ineligible books, got %d", fake.prepared)
	}
}

// a failed prefetch marks every eligible book failed instead of
// spamming one error per book
func TestSyncActionPrefetchFailureFailsAll(t *testing.T) {
	reads := []source.BookContext{
		{Current: source.Book{BookName: "The Hobbit"}},
		{Current: source.Book{BookName: "Ineligible"}},
	}

	var output bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&output)
	t.Cleanup(func() { log.Logger = previous })

	fake := &fakeTarget{name: "fake", eligible: true, prepareErr: errors.New("boom")}
	action := NewSyncAction(&fakeSource{reads: reads}, []target.SyncTarget{fake}, false)
	if err := action.Sync(); err != nil {
		t.Fatalf("Sync() error: %v", err)
	}
	if fake.calls != 0 {
		t.Errorf("expected no per-book updates after a failed prefetch, got %d", fake.calls)
	}
	if !strings.Contains(output.String(), `"failed":1`) {
		t.Errorf("expected the eligible book to count as failed, got: %s", output.String())
	}
}
