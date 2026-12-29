package target

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/Khan/genqlient/graphql"
	"github.com/RobBrazier/readflow/internal/source"
	"github.com/hashicorp/go-retryablehttp"
	"github.com/rs/zerolog/log"

	slogzerolog "github.com/samber/slog-zerolog/v2"
)

type Target struct {
	Name   string
	ApiUrl string
	// DryRun targets fetch their current state so they can report what
	// would change, but never send the mutation calls
	DryRun bool
	// Quiet hides the per-book "Up to date" lines; the summary and
	// any would-be change still log
	Quiet bool
	SyncTarget
}

type GraphQLTarget struct{}

type authTransport struct {
	key     string
	wrapped http.RoundTripper
}

type SyncTarget interface {
	GetName() string
	ShouldProcess(book source.BookContext) bool
	// Prepare prefetches the remote state of every eligible book in
	// one go, so the per-book UpdateReadStatus calls can come from a
	// local cache instead of one lookup per book
	Prepare(books []source.BookContext) error
	// UpdateReadStatus brings the target in line with the local progress
	// and returns the outcome: whether a mutation was sent (or would
	// have been, in dry-run mode), and any error encountered
	UpdateReadStatus(book source.BookContext) (Outcome, error)
}

// Outcome is what a target did with a book
type Outcome int

const (
	// OutcomeUpdated: the target was, or in dry-run would have been,
	// changed to match the local progress
	OutcomeUpdated Outcome = iota
	// OutcomeUpToDate: the target already matched the local progress
	OutcomeUpToDate
	// OutcomeSkipped: nothing to do - e.g. the book isn't tracked on
	// the target's account
	OutcomeSkipped
)

// sourceStarted returns when the source says the user started reading,
// falling back to the last progress update; zero when the source knows
// neither (the CWA API carries no reading timestamps)
func sourceStarted(book source.Book) time.Time {
	if !book.StartedAt.IsZero() {
		return book.StartedAt.Time
	}
	return book.LastUpdated.Time
}

// sourceFinished returns when the source says the read status flipped
// to finished (the closest thing to a finished time app.db holds);
// zero when unknown
func sourceFinished(book source.Book) time.Time {
	return book.FinishedAt.Time
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", t.key))
	return t.wrapped.RoundTrip(req)
}

func (g *GraphQLTarget) getClient(url, token string) graphql.Client {
	retryClient := retryablehttp.NewClient()
	retryClient.HTTPClient = &http.Client{
		Transport: &authTransport{
			key:     token,
			wrapped: http.DefaultTransport,
		},
	}
	logger := log.With().Str("client", "graphql").Logger()
	retryClient.Logger = slog.New(
		slogzerolog.Option{
			Level:  slog.LevelDebug,
			Logger: &logger,
		}.NewZerologHandler(),
	)
	httpClient := retryClient.StandardClient()
	return graphql.NewClient(url, httpClient)
}

func (t *Target) GetName() string {
	return t.Name
}

// SetQuiet hides the per-book "Up to date" lines on this target
func (t *Target) SetQuiet(quiet bool) {
	t.Quiet = quiet
}

func GetTargets(ctx context.Context, dryRun, quiet bool) map[string]SyncTarget {
	targets := map[string]SyncTarget{
		"anilist":   NewAnilistTarget(ctx, dryRun),
		"hardcover": NewHardcoverTarget(ctx, dryRun),
	}
	for _, t := range targets {
		if quietable, ok := t.(interface{ SetQuiet(bool) }); ok {
			quietable.SetQuiet(quiet)
		}
	}
	return targets
}
