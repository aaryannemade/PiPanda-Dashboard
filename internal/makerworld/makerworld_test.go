package makerworld

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serve(t *testing.T, status int, body string, uri *string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if uri != nil {
			*uri = r.RequestURI
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	client := New()
	client.BaseURL = server.URL
	return client
}

func TestBrowse(t *testing.T) {
	const hit = `{"id":3047341,"title":"Benchy","slug":"benchy","cover":"https://x/a.jpg","likeCount":3,"collectionCount":2,"nsfw":false,"designCreator":{"name":"OLIVER"}}`
	var uri string
	client := serve(t, 200, `{"total":7122,"hits":[`+hit+`,"junk"]}`, &uri)
	page, err := client.Browse(context.Background(), "nuts & bolts", 24, 500)
	if err != nil {
		t.Fatal(err)
	}
	if uri != "/api/v1/search-service/search/design?keyword=nuts+%26+bolts&offset=24&limit=48" {
		t.Errorf("search used %s", uri)
	}
	want := Model{ID: 3047341, Title: "Benchy", Cover: "https://x/a.jpg", Creator: "OLIVER", LikeCount: 3, CollectionCount: 2, URL: modelURL + "3047341-benchy"}
	if page.Total != 7122 || page.Count != 1 || page.Models[0] != want {
		t.Errorf("got %+v", page)
	}
	if _, err := client.Browse(context.Background(), "", 0, 0); err != nil || uri != "/api/v1/search-service/select/design?offset=0&limit=24" {
		t.Errorf("feed used %s, %v", uri, err)
	}
}

func TestBrowseReplies(t *testing.T) {
	for body, want := range map[string]error{`{"total":0,"hits":null}`: nil, `{"total":3}`: ErrUnexpected, `[]`: ErrUnexpected, `nope`: ErrUnexpected} {
		if _, err := serve(t, 200, body, nil).Browse(context.Background(), "", 0, 0); !errors.Is(err, want) {
			t.Errorf("%s: %v", body, err)
		}
	}
	if _, err := serve(t, 500, "", nil).Browse(context.Background(), "", 0, 0); !errors.Is(err, ErrUnreachable) {
		t.Errorf("500: %v", err)
	}
	if _, err := serve(t, 200, strings.Repeat(" ", bodyLimit+1), nil).Browse(context.Background(), "", 0, 0); !errors.Is(err, ErrUnexpected) {
		t.Errorf("oversized: %v", err)
	}
}

func TestDetail(t *testing.T) {
	pictures := `{"url":""},"junk"`
	for i := range maxPictures + 5 {
		pictures += fmt.Sprintf(`,{"url":"https://x/%d.jpg"}`, i)
	}
	detail, err := serve(t, 200, `{"id":1,"coverUrl":"https://x/a.jpg","summary":"<p>hi</p>","license":"BY-NC","commentCount":4,
		"tags":["A","","b"],"categories":[{"id":1,"name":"Decor"}],"instances":[{"id":1},{"id":2}],
		"designExtension":{"design_pictures":[`+pictures+`]}}`, nil).Detail(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Model.Cover != "https://x/a.jpg" || detail.InstanceCount != 2 || len(detail.Tags) != 2 ||
		detail.Categories[0] != "Decor" || len(detail.Pictures) != maxPictures || detail.Pictures[0] != "https://x/0.jpg" {
		t.Errorf("got %+v", detail)
	}
	for _, body := range []string{`{"id":1}`, `{"id":1,"designExtension":null,"tags":null}`, `{"id":1,"designExtension":{"design_pictures":7}}`} {
		if _, err := serve(t, 200, body, nil).Detail(context.Background(), 1); err != nil {
			t.Errorf("%s: %v", body, err)
		}
	}
	if _, err := serve(t, 200, `{"code":404,"error":"gone"}`, nil).Detail(context.Background(), 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("withdrawn: %v", err)
	}
}
