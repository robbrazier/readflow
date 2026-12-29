package source

const CHAPTERS_QUERY = "SELECT id FROM calibre.custom_columns WHERE label = ?;"

// I'd love to compress these into one query, but can't figure out a SQL query that still passes if a table doesn't exist
const RECENT_READS_QUERY = `
SELECT
    b.id as book_id,
    b.title AS book_name,
    s.id AS series_id,
    b.series_index as book_series_index,
    i_isbn.val as isbn,
    i_anilist.val as anilist_id,
    COALESCE(i_hc_slug.val, i_hardcover.val) as hardcover_slug,
    i_hc_id.val as hardcover_book_id,
    i_hc_edition.val as hardcover_edition_id,
    kb.progress_percent as progress_percent,
    brl.read_status as read_status,
    brl.last_time_started_reading as started_at,
    krs.last_modified as last_updated,
    CASE WHEN brl.read_status = 1 THEN brl.last_modified ELSE NULL END as finished_at,
    c.value as chapter_count
FROM
    book_read_link brl
LEFT JOIN
    calibre.books b ON b.id = brl.book_id
LEFT JOIN
    calibre.books_series_link bsl ON bsl.book = b.id
LEFT JOIN
    calibre.series s ON bsl.series = s.id
LEFT JOIN
    calibre.identifiers i_isbn ON i_isbn.book = b.id AND i_isbn.type = 'isbn'
LEFT JOIN
    calibre.identifiers i_anilist ON i_anilist.book = b.id AND i_anilist.type = 'anilist'
LEFT JOIN
    calibre.identifiers i_hardcover ON i_hardcover.book = b.id AND i_hardcover.type = 'hardcover'
LEFT JOIN
    calibre.identifiers i_hc_slug ON i_hc_slug.book = b.id AND i_hc_slug.type = 'hardcover-slug'
LEFT JOIN
    calibre.identifiers i_hc_id ON i_hc_id.book = b.id AND i_hc_id.type = 'hardcover-id'
LEFT JOIN
    calibre.identifiers i_hc_edition ON i_hc_edition.book = b.id AND i_hc_edition.type = 'hardcover-edition'
LEFT JOIN
    calibre.%s c ON c.book = b.id
LEFT JOIN
    kobo_reading_state krs ON krs.book_id = b.id
LEFT JOIN
    kobo_bookmark kb ON kb.kobo_reading_state_id = krs.id
WHERE
    krs.last_modified > datetime('now', ?)
    AND kb.progress_percent IS NOT NULL
    AND brl.read_status != 0;
`
const RECENT_READS_QUERY_RANKED = `
WITH ranked_books AS (
    SELECT
        b.id as book_id,
        b.title AS book_name,
        s.id AS series_id,
        b.series_index as book_series_index,
		i_isbn.val as isbn,
        i_anilist.val as anilist_id,
        i_hardcover.val as hardcover_id,
        kb.progress_percent as progress_percent,
        brl.read_status as read_status,
        brl.last_time_started_reading as started_at,
        krs.last_modified as last_updated,
        CASE WHEN brl.read_status = 1 THEN brl.last_modified ELSE NULL END as finished_at,
        c.value as chapter_count,
        CASE 
            WHEN s.id IS NOT NULL THEN ROW_NUMBER() OVER (PARTITION BY s.id ORDER BY b.series_index DESC)
            ELSE 1
        END as rn
    FROM
        book_read_link brl
    LEFT JOIN
        calibre.books b ON b.id = brl.book_id
    LEFT JOIN
        calibre.books_series_link bsl ON bsl.book = b.id
    LEFT JOIN
        calibre.series s ON bsl.series = s.id
	LEFT JOIN
        calibre.identifiers i_isbn ON i_isbn.book = b.id AND i_isbn.type = 'isbn'
    LEFT JOIN
        calibre.identifiers i_anilist ON i_anilist.book = b.id AND i_anilist.type = 'anilist'
    LEFT JOIN
        calibre.identifiers i_hardcover ON i_hardcover.book = b.id AND i_hardcover.type = 'hardcover'
    LEFT JOIN
        calibre.%s c ON c.book = b.id
    LEFT JOIN
        kobo_reading_state krs ON krs.book_id = b.id
    LEFT JOIN
        kobo_bookmark kb ON kb.kobo_reading_state_id = krs.id
    WHERE
        krs.last_modified > datetime('now', ?)
        AND kb.progress_percent IS NOT NULL
        AND brl.read_status != 0
) SELECT
    book_id,
    book_name,
    series_id,
    book_series_index,
    read_status,
    started_at,
    last_updated,
    finished_at,
	isbn,
    anilist_id,
    hardcover_id,
    progress_percent,
    chapter_count
FROM
    ranked_books
WHERE
    rn = 1
    AND (anilist_id IS NOT NULL OR hardcover_id IS NOT NULL)
ORDER BY
    series_id NULLS LAST, book_series_index DESC;
`

const RECENT_READS_QUERY_NO_CHAPTERS = `
SELECT
    b.id as book_id,
    b.title AS book_name,
    s.id AS series_id,
    b.series_index as book_series_index,
    i_isbn.val as isbn,
    i_anilist.val as anilist_id,
    COALESCE(i_hc_slug.val, i_hardcover.val) as hardcover_slug,
    i_hc_id.val as hardcover_book_id,
    i_hc_edition.val as hardcover_edition_id,
    kb.progress_percent as progress_percent,
    brl.read_status as read_status,
    brl.last_time_started_reading as started_at,
    krs.last_modified as last_updated,
    CASE WHEN brl.read_status = 1 THEN brl.last_modified ELSE NULL END as finished_at,
    NULL as chapter_count
FROM
    book_read_link brl
LEFT JOIN
    calibre.books b ON b.id = brl.book_id
LEFT JOIN
    calibre.books_series_link bsl ON bsl.book = b.id
LEFT JOIN
    calibre.series s ON bsl.series = s.id
LEFT JOIN
    calibre.identifiers i_isbn ON i_isbn.book = b.id AND i_isbn.type = 'isbn'
LEFT JOIN
    calibre.identifiers i_anilist ON i_anilist.book = b.id AND i_anilist.type = 'anilist'
LEFT JOIN
    calibre.identifiers i_hardcover ON i_hardcover.book = b.id AND i_hardcover.type = 'hardcover'
LEFT JOIN
    calibre.identifiers i_hc_slug ON i_hc_slug.book = b.id AND i_hc_slug.type = 'hardcover-slug'
LEFT JOIN
    calibre.identifiers i_hc_id ON i_hc_id.book = b.id AND i_hc_id.type = 'hardcover-id'
LEFT JOIN
    calibre.identifiers i_hc_edition ON i_hc_edition.book = b.id AND i_hc_edition.type = 'hardcover-edition'
LEFT JOIN
    kobo_reading_state krs ON krs.book_id = b.id
LEFT JOIN
    kobo_bookmark kb ON kb.kobo_reading_state_id = krs.id
WHERE
    krs.last_modified > datetime('now', ?)
    AND kb.progress_percent IS NOT NULL
    AND brl.read_status != 0
`
const RECENT_READS_QUERY_NO_CHAPTERS_RANKED = `
WITH ranked_books AS (
    SELECT
        b.id as book_id,
        b.title AS book_name,
        s.id AS series_id,
        b.series_index as book_series_index,
		i_isbn.val as isbn,
        i_anilist.val as anilist_id,
        i_hardcover.val as hardcover_id,
        kb.progress_percent as progress_percent,
        brl.read_status as read_status,
        brl.last_time_started_reading as started_at,
        krs.last_modified as last_updated,
        CASE WHEN brl.read_status = 1 THEN brl.last_modified ELSE NULL END as finished_at,
        NULL as chapter_count,
        CASE 
            WHEN s.id IS NOT NULL THEN ROW_NUMBER() OVER (PARTITION BY s.id ORDER BY b.series_index DESC)
            ELSE 1
        END as rn
    FROM
        book_read_link brl
    LEFT JOIN
        calibre.books b ON b.id = brl.book_id
    LEFT JOIN
        calibre.books_series_link bsl ON bsl.book = b.id
    LEFT JOIN
        calibre.series s ON bsl.series = s.id
	LEFT JOIN
        calibre.identifiers i_isbn ON i_isbn.book = b.id AND i_isbn.type = 'isbn'
    LEFT JOIN
        calibre.identifiers i_anilist ON i_anilist.book = b.id AND i_anilist.type = 'anilist'
    LEFT JOIN
        calibre.identifiers i_hardcover ON i_hardcover.book = b.id AND i_hardcover.type = 'hardcover'
    LEFT JOIN
        kobo_reading_state krs ON krs.book_id = b.id
    LEFT JOIN
        kobo_bookmark kb ON kb.kobo_reading_state_id = krs.id
    WHERE
        krs.last_modified > datetime('now', ?)
        AND kb.progress_percent IS NOT NULL
        AND brl.read_status != 0
) SELECT
    book_id,
    book_name,
    series_id,
    book_series_index,
    read_status,
    started_at,
    last_updated,
    finished_at,
	isbn,
    anilist_id,
    hardcover_id,
    progress_percent,
    chapter_count
FROM
    ranked_books
WHERE
    rn = 1
    AND (anilist_id IS NOT NULL OR hardcover_id IS NOT NULL)
ORDER BY
    series_id NULLS LAST, book_series_index DESC;
`

const PREVIOUS_BOOKS_IN_SERIES_QUERY = `
SELECT 
    b.id AS book_id,
    b.title AS book_name,
	bsl.series AS series_id,
    b.series_index AS book_series_index,
	brl.read_status as read_status,
	brl.last_time_started_reading as started_at,
	NULL as last_updated,
	CASE WHEN brl.read_status = 1 THEN brl.last_modified ELSE NULL END as finished_at,
	i_isbn.val AS isbn,
    i_anilist.val AS anilist_id,
	COALESCE(i_hc_slug.val, i_hardcover.val) AS hardcover_slug,
	i_hc_id.val AS hardcover_book_id,
	i_hc_edition.val AS hardcover_edition_id,
	NULL AS progress_percent,
    c.value AS chapter_count
FROM 
    calibre.books b
INNER JOIN 
    calibre.books_series_link bsl ON b.id = bsl.book
LEFT JOIN
	calibre.identifiers i_isbn ON i_isbn.book = b.id AND i_isbn.type = 'isbn'
LEFT JOIN
	calibre.identifiers i_anilist ON i_anilist.book = b.id AND i_anilist.type = 'anilist'
LEFT JOIN
	calibre.identifiers i_hardcover ON i_hardcover.book = b.id AND i_hardcover.type = 'hardcover'
LEFT JOIN
	calibre.identifiers i_hc_slug ON i_hc_slug.book = b.id AND i_hc_slug.type = 'hardcover-slug'
LEFT JOIN
	calibre.identifiers i_hc_id ON i_hc_id.book = b.id AND i_hc_id.type = 'hardcover-id'
LEFT JOIN
	calibre.identifiers i_hc_edition ON i_hc_edition.book = b.id AND i_hc_edition.type = 'hardcover-edition'
LEFT JOIN 
    calibre.%s c ON b.id = c.book
LEFT JOIN
	book_read_link brl ON brl.book_id = b.id
WHERE 
    bsl.series = ?
	AND b.series_index < ?
ORDER BY 
    b.series_index;
`

const PREVIOUS_BOOKS_IN_SERIES_QUERY_NO_CHAPTERS = `
SELECT 
    b.id AS book_id,
    b.title AS book_name,
	bsl.series AS series_id,
    b.series_index AS book_series_index,
	brl.read_status as read_status,
	brl.last_time_started_reading as started_at,
	NULL as last_updated,
	CASE WHEN brl.read_status = 1 THEN brl.last_modified ELSE NULL END as finished_at,
	i_isbn.val AS isbn,
    i_anilist.val AS anilist_id,
	COALESCE(i_hc_slug.val, i_hardcover.val) AS hardcover_slug,
	i_hc_id.val AS hardcover_book_id,
	i_hc_edition.val AS hardcover_edition_id,
	NULL AS progress_percent,
    NULL AS chapter_count
FROM 
    calibre.books b
INNER JOIN 
    calibre.books_series_link bsl ON b.id = bsl.book
LEFT JOIN
	calibre.identifiers i_isbn ON i_isbn.book = b.id AND i_isbn.type = 'isbn'
LEFT JOIN
	calibre.identifiers i_anilist ON i_anilist.book = b.id AND i_anilist.type = 'anilist'
LEFT JOIN
	calibre.identifiers i_hardcover ON i_hardcover.book = b.id AND i_hardcover.type = 'hardcover'
LEFT JOIN
	calibre.identifiers i_hc_slug ON i_hc_slug.book = b.id AND i_hc_slug.type = 'hardcover-slug'
LEFT JOIN
	calibre.identifiers i_hc_id ON i_hc_id.book = b.id AND i_hc_id.type = 'hardcover-id'
LEFT JOIN
	calibre.identifiers i_hc_edition ON i_hc_edition.book = b.id AND i_hc_edition.type = 'hardcover-edition'
LEFT JOIN
	book_read_link brl ON brl.book_id = b.id
WHERE 
    bsl.series = ?
	AND b.series_index < ?
ORDER BY 
    b.series_index;
`
