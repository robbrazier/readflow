package sync

import (
	"testing"

	"github.com/RobBrazier/readflow/internal/source"
	"github.com/RobBrazier/readflow/internal/target"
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
	calls    int
}

func (f *fakeTarget) GetName() string { return f.name }
func (f *fakeTarget) ShouldProcess(source.BookContext) bool {
	return f.eligible
}
func (f *fakeTarget) UpdateReadStatus(source.BookContext) error {
	f.calls++
	return nil
}

func pointer[T any](value T) *T { return &value }

func TestSyncActionDryRun(t *testing.T) {
	reads := []source.BookContext{
		{Current: source.Book{
			BookName:        "The Hobbit",
			HardcoverID:     pointer("the-hobbit"),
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

	action := NewSyncAction(&fakeSource{reads: reads}, targets, true)
	if _, err := action.Sync(); err != nil {
		t.Fatalf("Sync() error: %v", err)
	}
	if fake.calls != 0 {
		t.Errorf("expected no target updates in dry-run mode, got %d", fake.calls)
	}

	action = NewSyncAction(&fakeSource{reads: reads}, targets, false)
	if _, err := action.Sync(); err != nil {
		t.Fatalf("Sync() error: %v", err)
	}
	if fake.calls != len(reads) {
		t.Errorf("expected %d target updates, got %d", len(reads), fake.calls)
	}
}

func TestSyncActionSkipsIneligibleBooks(t *testing.T) {
	reads := []source.BookContext{
		{Current: source.Book{BookName: "No identifiers"}}, // ShouldProcess would be false
	}

	fake := &fakeTarget{name: "fake", eligible: false}
	targets := []target.SyncTarget{fake}

	action := NewSyncAction(&fakeSource{reads: reads}, targets, false)
	if _, err := action.Sync(); err != nil {
		t.Fatalf("Sync() error: %v", err)
	}
	if fake.calls != 0 {
		t.Errorf("expected no target updates for ineligible books, got %d", fake.calls)
	}
}
