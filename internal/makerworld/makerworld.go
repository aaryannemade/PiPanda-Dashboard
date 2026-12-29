// Package makerworld browses models on makerworld.com.
//
// There is no published API; these are the endpoints the website itself calls.
// Every request is anonymous. Replies are cut down to the fields the dashboard
// draws: a raw page of 24 results is about 80 KB of mostly bookkeeping.
package makerworld

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"git.hellish.dev/adg/pipanda-dashboard/internal/fetch"
)

var (
	ErrNotFound    = errors.New("model not found")
	ErrUnexpected  = errors.New("unexpected makerworld response")
	ErrUnreachable = errors.New("makerworld is unreachable")
)

const (
	DefaultPageSize = 24
	maxPageSize     = 48
	maxPictures     = 12
	bodyLimit       = 4 << 20
	modelURL        = "https://makerworld.com/en/models/"
)

type Model struct {
	ID              int64  `json:"id"`
	Title           string `json:"title"`
	Cover           string `json:"cover"`
	Creator         string `json:"creator"`
	LikeCount       int64  `json:"like_count"`
	DownloadCount   int64  `json:"download_count"`
	PrintCount      int64  `json:"print_count"`
	CollectionCount int64  `json:"collection_count"`
	NSFW            bool   `json:"nsfw"`
	URL             string `json:"url"`
}

type Page struct {
	// Total is capped at 10000 by MakerWorld.
	Total  int64   `json:"total"`
	Offset int     `json:"offset"`
	Count  int     `json:"count"`
	Models []Model `json:"models"`
}

type Detail struct {
	Model Model `json:"model"`
	// SummaryHTML is third-party markup. Never render it as HTML.
	SummaryHTML   string   `json:"summary_html"`
	License       string   `json:"license"`
	Tags          []string `json:"tags"`
	Categories    []string `json:"categories"`
	InstanceCount int      `json:"instance_count"`
	CommentCount  int64    `json:"comment_count"`
	Pictures      []string `json:"pictures"`
}

type Client struct {
	BaseURL string
	HTTP    *http.Client
	// slot allows one request at a time, which bounds memory on the Pi and
	// keeps the load on someone else's API low.
	slot chan struct{}
}

func New() *Client {
	return &Client{
		"https://makerworld.com",
		&http.Client{Timeout: 20 * time.Second, CheckRedirect: fetch.Redirects(3)},
		make(chan struct{}, 1),
	}
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	select {
	case c.slot <- struct{}{}:
		defer func() { <-c.slot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return ErrUnexpected
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "pipanda/1 (+https://git.hellish.dev/adg/pipanda-dashboard)")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return ErrUnreachable
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if res.StatusCode != http.StatusOK {
		return ErrUnreachable
	}
	body, err := fetch.ReadAll(res.Body, bodyLimit)
	if errors.Is(err, fetch.ErrTooLarge) {
		return ErrUnexpected
	} else if err != nil {
		return ErrUnreachable
	}
	if json.Unmarshal(body, out) != nil {
		return ErrUnexpected
	}
	return nil
}

// lenient decodes a field, leaving it empty when its type is not as expected.
type lenient[T any] struct{ Value T }

func (l *lenient[T]) UnmarshalJSON(data []byte) error {
	var v T
	if json.Unmarshal(data, &v) == nil {
		l.Value = v
	}
	return nil
}

type named struct {
	Name fetch.Text `json:"name"`
}

type design struct {
	ID    fetch.Int  `json:"id"`
	Title fetch.Text `json:"title"`
	Slug  fetch.Text `json:"slug"`
	// Search results call this cover, design records call it coverUrl.
	Cover           fetch.Text     `json:"cover"`
	CoverURL        fetch.Text     `json:"coverUrl"`
	Creator         lenient[named] `json:"designCreator"`
	LikeCount       fetch.Int      `json:"likeCount"`
	DownloadCount   fetch.Int      `json:"downloadCount"`
	PrintCount      fetch.Int      `json:"printCount"`
	CollectionCount fetch.Int      `json:"collectionCount"`
	NSFW            lenient[bool]  `json:"nsfw"`
}

func (d design) model() Model {
	cover := d.Cover
	if cover == "" {
		cover = d.CoverURL
	}
	link := fmt.Sprintf("%s%d", modelURL, d.ID.Value)
	if d.Slug != "" {
		link += "-" + url.PathEscape(string(d.Slug))
	}
	return Model{
		ID: d.ID.Value, Title: string(d.Title), Cover: string(cover), Creator: string(d.Creator.Value.Name),
		LikeCount: d.LikeCount.Value, DownloadCount: d.DownloadCount.Value, PrintCount: d.PrintCount.Value,
		CollectionCount: d.CollectionCount.Value, NSFW: d.NSFW.Value, URL: link,
	}
}

// Browse searches, or returns the newest models when keyword is empty.
//
// The two paths are not interchangeable: `select/design` accepts a keyword and
// answers 200, but always with zero results.
func (c *Client) Browse(ctx context.Context, keyword string, offset, limit int) (*Page, error) {
	if limit <= 0 {
		limit = DefaultPageSize
	}
	offset = max(offset, 0)
	path := "/api/v1/search-service/select/design?"
	if keyword != "" {
		path = "/api/v1/search-service/search/design?keyword=" + url.QueryEscape(keyword) + "&"
	}
	path += fmt.Sprintf("offset=%d&limit=%d", offset, min(limit, maxPageSize))

	var body struct {
		Total fetch.Int       `json:"total"`
		Hits  json.RawMessage `json:"hits"`
	}
	if err := c.get(ctx, path, &body); err != nil {
		return nil, err
	}
	var hits []lenient[*design]
	// Null means no results; absent means the API changed.
	if body.Hits == nil || json.Unmarshal(body.Hits, &hits) != nil {
		return nil, ErrUnexpected
	}
	page := &Page{Total: body.Total.Value, Offset: offset, Models: []Model{}}
	for _, hit := range hits {
		if hit.Value != nil {
			page.Models = append(page.Models, hit.Value.model())
		}
	}
	page.Count = len(page.Models)
	return page, nil
}

func (c *Client) Detail(ctx context.Context, id int64) (*Detail, error) {
	var body struct {
		design
		Summary      fetch.Text                `json:"summary"`
		License      fetch.Text                `json:"license"`
		Tags         lenient[[]fetch.Text]     `json:"tags"`
		Categories   lenient[[]lenient[named]] `json:"categories"`
		Instances    lenient[[]struct{}]       `json:"instances"`
		CommentCount fetch.Int                 `json:"commentCount"`
		Extension    lenient[struct {
			Pictures lenient[[]lenient[struct {
				URL fetch.Text `json:"url"`
			}]] `json:"design_pictures"`
		}] `json:"designExtension"`
	}
	if err := c.get(ctx, fmt.Sprintf("/api/v1/design-service/design/%d", id), &body); err != nil {
		return nil, err
	}
	// A withdrawn design answers 200 with an error body.
	if !body.ID.Valid {
		return nil, ErrNotFound
	}
	out := &Detail{
		Model: body.model(), SummaryHTML: string(body.Summary), License: string(body.License),
		Tags: []string{}, Categories: []string{}, Pictures: []string{},
		InstanceCount: len(body.Instances.Value), CommentCount: body.CommentCount.Value,
	}
	for _, tag := range body.Tags.Value {
		if tag != "" {
			out.Tags = append(out.Tags, string(tag))
		}
	}
	for _, category := range body.Categories.Value {
		if category.Value.Name != "" {
			out.Categories = append(out.Categories, string(category.Value.Name))
		}
	}
	for _, picture := range body.Extension.Value.Pictures.Value {
		if picture.Value.URL != "" && len(out.Pictures) < maxPictures {
			out.Pictures = append(out.Pictures, string(picture.Value.URL))
		}
	}
	return out, nil
}
