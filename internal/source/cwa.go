package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RobBrazier/readflow/internal/config"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

const (
	cwaAPIPrefix  = "api/v1"
	cwaPerPage    = 200 // the API clamps per_page to 200
	cwaMaxPages   = 10
	cwaTimeoutSec = 30
)

const (
	cwaStatusUnread     = "unread"
	cwaStatusInProgress = "in_progress"
	cwaStatusFinished   = "finished"
)

// cwaSource talks to Calibre-Web Automated 5.0's JSON API (/api/v1).
// Unlike the database source it only needs network access to the server,
// so the calibre and calibre-web sqlite files don't have to be mounted.
// https://calibre-web-automated.org/
type cwaSource struct {
	log      zerolog.Logger
	syncDays int
	baseURL  string
	username string
	password string
	// calibre custom column label holding chapter counts, e.g. "chapters"
	chapterLabel string

	client   *http.Client
	mu       sync.Mutex
	loggedIn bool
}

type cwaSeries struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type cwaBookListItem struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	// list rows carry the series as a plain name plus a separate id
	Series      *string  `json:"series"`
	SeriesID    *int     `json:"series_id"`
	SeriesIndex *float64 `json:"series_index"`
	Read        bool     `json:"read"`
	ReadStatus  string   `json:"read_status"`
	Progress    *float64 `json:"progress"`
	Archived    bool     `json:"archived"`
}

type cwaIdentifier struct {
	Type string `json:"type"`
	Val  string `json:"val"`
}

type cwaColumnValue struct {
	Value any `json:"value"`
}

type cwaCustomColumn struct {
	ID       int              `json:"id"`
	Label    string           `json:"label"`
	Name     string           `json:"name"`
	Datatype string           `json:"datatype"`
	Values   []cwaColumnValue `json:"values"`
}

type cwaBookDetail struct {
	cwaBookListItem
	// book details carry the series as an object instead
	Series        *cwaSeries        `json:"series"`
	Identifiers   []cwaIdentifier   `json:"identifiers"`
	CustomColumns []cwaCustomColumn `json:"custom_columns"`
}

type cwaPage[T any] struct {
	Items   []T `json:"items"`
	Page    int `json:"page"`
	PerPage int `json:"per_page"`
	Total   int `json:"total"`
	Pages   int `json:"pages"`
}

type cwaErrorResponse struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// the API sorts books by when the signed-in user last read them, on any device;
// books they never opened come last, so it works as "recent reads" for a source
// that can't filter by date server-side (list rows carry no last-read timestamp)
func (s *cwaSource) getRecentCandidates() ([]cwaBookListItem, error) {
	candidates := []cwaBookListItem{}
	for page := 1; page <= s.pageBudget(); page++ {
		endpoint := s.endpoint(cwaAPIPrefix, "books")
		query := endpoint.Query()
		query.Set("sort", "lastread")
		query.Set("per_page", strconv.Itoa(cwaPerPage))
		query.Set("page", strconv.Itoa(page))
		endpoint.RawQuery = query.Encode()

		var result cwaPage[cwaBookListItem]
		if err := s.get(endpoint, &result); err != nil {
			return nil, err
		}

		marked := 0
		for _, item := range result.Items {
			if item.Progress != nil || item.ReadStatus != cwaStatusUnread {
				candidates = append(candidates, item)
				marked++
			}
		}
		s.log.Debug().
			Int("page", page).
			Int("total", len(result.Items)).
			Int("candidates", marked).
			Msg("Fetched recent reads page")

		// once a whole page holds neither progress nor a read mark,
		// the books the user actually opened are all behind us
		if marked == 0 || page >= result.Pages {
			break
		}
	}
	return candidates, nil
}

func (s *cwaSource) getBookDetail(id int) (*cwaBookDetail, error) {
	endpoint := s.endpoint(cwaAPIPrefix, "books", strconv.Itoa(id))
	var detail cwaBookDetail
	if err := s.get(endpoint, &detail); err != nil {
		return nil, err
	}
	return &detail, nil
}

func (s *cwaSource) getPreviousBooks(item cwaBookListItem, bookLog zerolog.Logger) []Book {
	if item.SeriesID == nil {
		bookLog.Info().Msg("Skipping retrieval of previous books as this book has no series")
		return nil
	}

	previous := []Book{}
collect:
	for page := 1; ; page++ {
		endpoint := s.endpoint(cwaAPIPrefix, "browse", "series", strconv.Itoa(*item.SeriesID), "books")
		query := endpoint.Query()
		query.Set("sort", "seriesasc")
		query.Set("per_page", strconv.Itoa(cwaPerPage))
		query.Set("page", strconv.Itoa(page))
		endpoint.RawQuery = query.Encode()

		var result cwaPage[cwaBookListItem]
		if err := s.get(endpoint, &result); err != nil {
			bookLog.Error().Err(err).Msg("Unable to get previous books for")
			return previous
		}

		for _, entry := range result.Items {
			if entry.SeriesIndex == nil {
				continue
			}
			// the series list is sorted by series index, so the first
			// book at or after the current one ends the previous ones
			if *entry.SeriesIndex >= *item.SeriesIndex {
				break collect
			}
			previous = append(previous, s.toBook(entry, nil))
		}
		if page >= result.Pages {
			break
		}
	}

	if s.chapterLabel != "" {
		// chapter counts only live in the book details
		for index := range previous {
			detail, err := s.getBookDetail(previous[index].BookID)
			if err != nil {
				bookLog.Error().Err(err).Int("id", previous[index].BookID).Msg("Unable to get chapter count for previous book")
				continue
			}
			previous[index].ChapterCount = s.chapterCount(detail)
		}
	}
	return previous
}

func (s *cwaSource) GetRecentReads() ([]BookContext, error) {
	s.log.Debug().Int("days", s.syncDays).Int("pages", s.pageBudget()).Msg("Running source query with")

	candidates, err := s.getRecentCandidates()
	if err != nil {
		return nil, err
	}

	recent := []BookContext{}
	for _, item := range candidates {
		bookLog := s.log.With().Str("book", item.Title).Logger()

		detail, err := s.getBookDetail(item.ID)
		if err != nil {
			bookLog.Error().Err(err).Msg("Unable to get book details - skipping")
			continue
		}

		context := BookContext{
			Current: s.toBook(item, detail),
		}
		context.Previous = s.getPreviousBooks(item, bookLog)
		recent = append(recent, context)
	}
	return recent, nil
}

func (s *cwaSource) toBook(item cwaBookListItem, detail *cwaBookDetail) Book {
	book := Book{
		BookID:          item.ID,
		BookName:        item.Title,
		ReadStatus:      cwaReadStatus(item.ReadStatus),
		ProgressPercent: item.Progress,
		SeriesID:        item.SeriesID,
	}
	book.BookSeriesIndex = cwaSeriesIndex(item.SeriesIndex)

	if detail != nil {
		var isbn, anilistID, hardcoverID *string
		for _, identifier := range detail.Identifiers {
			value := identifier.Val
			switch {
			case strings.EqualFold(identifier.Type, "isbn"):
				isbn = &value
			case strings.EqualFold(identifier.Type, "anilist"):
				anilistID = &value
			case strings.EqualFold(identifier.Type, "hardcover"):
				hardcoverID = &value
			}
		}
		book.ISBN = isbn
		book.AnilistID = anilistID
		book.HardcoverID = hardcoverID
		book.ChapterCount = s.chapterCount(detail)
	}
	return book
}

func cwaReadStatus(status string) int {
	// the same integers book_read_link.read_status holds in app.db
	switch status {
	case cwaStatusFinished:
		return 1
	case cwaStatusInProgress:
		return 2
	default:
		return 0
	}
}

func cwaSeriesIndex(index *float64) *int {
	if index == nil {
		return nil
	}
	// truncate, like sqlite does when the database source scans the REAL column into an int
	value := int(*index)
	return &value
}

func (s *cwaSource) chapterCount(detail *cwaBookDetail) *int {
	if s.chapterLabel == "" {
		return nil
	}
	for _, column := range detail.CustomColumns {
		if column.Label != s.chapterLabel {
			continue
		}
		for _, entry := range column.Values {
			switch value := entry.Value.(type) {
			case float64:
				count := int(value)
				return &count
			case string:
				if count, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
					return &count
				}
			}
		}
	}
	return nil
}

// a page of lastread-sorted books roughly covers a week of reading; longer
// sync windows get proportionally more pages, capped to keep syncs bounded
func (s *cwaSource) pageBudget() int {
	weeks := int(math.Ceil(float64(s.syncDays) / 7))
	if weeks < 1 {
		weeks = 1
	}
	if weeks > cwaMaxPages {
		weeks = cwaMaxPages
	}
	return weeks
}

func (s *cwaSource) Init() error {
	return nil
}

func (s *cwaSource) endpoint(elems ...string) *url.URL {
	base, err := url.Parse(s.baseURL)
	if err != nil {
		log.Fatal().
			Err(err).
			Str("config key", "source.cwa.url").
			Msg("Unable to parse calibre-web-automated url")
	}
	return base.JoinPath(elems...)
}

func (s *cwaSource) getClient() *http.Client {
	if s.client == nil {
		jar, _ := cookiejar.New(nil)
		s.client = &http.Client{
			Jar:     jar,
			Timeout: cwaTimeoutSec * time.Second,
		}
	}
	return s.client
}

func (s *cwaSource) ensureLogin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loggedIn {
		return nil
	}
	if s.baseURL == "" {
		log.Fatal().
			Str("config key", "source.cwa.url").
			Msg("No calibre-web-automated url configured")
	}
	if s.username == "" || s.password == "" {
		log.Fatal().
			Strs("config keys", []string{"source.cwa.username", "source.cwa.password"}).
			Msg("Missing calibre-web-automated credentials")
	}

	// the login POST goes through the API's CSRF gate like every other mutation
	csrfEndpoint := s.endpoint(cwaAPIPrefix, "auth", "csrf")
	var csrf struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := s.request(http.MethodGet, csrfEndpoint, "", nil, &csrf); err != nil {
		return fmt.Errorf("unable to get csrf token: %w", err)
	}

	loginEndpoint := s.endpoint(cwaAPIPrefix, "auth", "login")
	payload, err := json.Marshal(map[string]string{
		"username": s.username,
		"password": s.password,
	})
	if err != nil {
		return err
	}
	response, err := s.doRequest(http.MethodPost, loginEndpoint, csrf.CSRFToken, payload)
	if err != nil {
		return fmt.Errorf("unable to reach calibre-web-automated: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf(
			"cwa login failed (%s): %s",
			response.Status,
			s.errorMessage(response.Body),
		)
	}
	s.loggedIn = true
	s.log.Debug().Msg("Logged in to calibre-web-automated")
	return nil
}

// get fetches an authenticated endpoint, logging in again if the session expired
func (s *cwaSource) get(endpoint *url.URL, out any) error {
	if err := s.ensureLogin(); err != nil {
		return err
	}

	response, err := s.doRequest(http.MethodGet, endpoint, "", nil)
	if err == nil && response.StatusCode == http.StatusUnauthorized {
		// the session expired mid-run: log in again and retry once
		_ = response.Body.Close()
		if err := s.relogin(); err != nil {
			return err
		}
		response, err = s.doRequest(http.MethodGet, endpoint, "", nil)
	}
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf(
			"GET %s failed (%s): %s",
			endpoint.Path,
			response.Status,
			s.errorMessage(response.Body),
		)
	}
	return json.NewDecoder(response.Body).Decode(out)
}

// request performs a plain HTTP call and decodes a JSON response;
// it knows nothing about the session, so login can use it too
func (s *cwaSource) request(method string, endpoint *url.URL, csrfToken string, payload []byte, out any) error {
	response, err := s.doRequest(method, endpoint, csrfToken, payload)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf(
			"%s %s failed (%s): %s",
			method,
			endpoint.Path,
			response.Status,
			s.errorMessage(response.Body),
		)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(response.Body).Decode(out)
}

func (s *cwaSource) doRequest(method string, endpoint *url.URL, csrfToken string, payload []byte) (*http.Response, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	request, err := http.NewRequest(method, endpoint.String(), body)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if csrfToken != "" {
		request.Header.Set("X-CSRFToken", csrfToken)
	}
	return s.getClient().Do(request)
}

func (s *cwaSource) relogin() error {
	s.mu.Lock()
	s.loggedIn = false
	s.mu.Unlock()
	return s.ensureLogin()
}

func (s *cwaSource) errorMessage(body io.Reader) string {
	content, err := io.ReadAll(io.LimitReader(body, 1024))
	if err != nil {
		return ""
	}
	var apiError cwaErrorResponse
	if err := json.Unmarshal(content, &apiError); err == nil && apiError.Error.Message != "" {
		return apiError.Error.Message
	}
	return strings.TrimSpace(string(content))
}

func NewCWASource(days int) Source {
	logger := log.With().Str("source", "cwa").Logger()
	return &cwaSource{
		log:          logger,
		syncDays:     days,
		baseURL:      strings.TrimSuffix(config.Get().String("source.cwa.url"), "/"),
		username:     config.Get().String("source.cwa.username"),
		password:     config.Get().String("source.cwa.password"),
		chapterLabel: config.Get().String("source.cwa.chapter_column"),
	}
}
