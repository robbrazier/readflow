package source

type Source interface {
	Init() error
	GetRecentReads() ([]BookContext, error)
}

type Book struct {
	BookID          int     `db:"book_id"`
	BookName        string  `db:"book_name"`
	SeriesID        *int    `db:"series_id"`
	BookSeriesIndex *int    `db:"book_series_index"`
	ReadStatus      int     `db:"read_status"`
	ISBN            *string `db:"isbn"`
	AnilistID       *string `db:"anilist_id"`
	// hardcover identifiers: numeric book and edition ids are preferred,
	// the legacy hardcover identifier holds a book slug
	HardcoverSlug      *string  `db:"hardcover_slug"`
	HardcoverBookID    *string  `db:"hardcover_book_id"`
	HardcoverEditionID *string  `db:"hardcover_edition_id"`
	ProgressPercent    *float64 `db:"progress_percent"`
	ChapterCount       *int     `db:"chapter_count"`
	// reading timestamps from the source, all zero when unknown: when
	// the user started the book, when reading progress last changed,
	// and when the read status flipped to finished
	StartedAt   Time `db:"started_at"`
	LastUpdated Time `db:"last_updated"`
	FinishedAt  Time `db:"finished_at"`
}

type BookContext struct {
	Current  Book
	Previous []Book
}

func GetSources(days int) map[string]Source {
	return map[string]Source{
		"database": NewDatabaseSource(days),
		"cwa":      NewCWASource(days),
	}
}
