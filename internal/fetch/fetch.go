// Package fetch holds the HTTP helpers shared by the upstream API clients.
package fetch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
)

// ErrTooLarge means a reply exceeded its cap. An unbounded read could exhaust
// the 512 MB Pi.
var ErrTooLarge = errors.New("response too large")

func ReadAll(body io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}

// Redirects follows up to max redirects, for GET requests only: a login POST
// must never be replayed against a redirect target.
func Redirects(limit int) func(*http.Request, []*http.Request) error {
	return func(_ *http.Request, via []*http.Request) error {
		if len(via) > limit || via[0].Method != http.MethodGet {
			return http.ErrUseLastResponse
		}
		return nil
	}
}

// Int accepts the numbers and quoted numbers these APIs mix freely. Anything
// else decodes as absent rather than failing the whole reply.
type Int struct {
	Value int64
	Valid bool
}

func (n *Int) UnmarshalJSON(data []byte) error {
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	text := string(data)
	if s, ok := v.(string); ok {
		text = s
	}
	*n = Int{}
	if i, err := strconv.ParseInt(text, 10, 64); err == nil {
		*n = Int{i, true}
	} else if f, ok := v.(float64); ok {
		*n = Int{int64(f), true}
	}
	return nil
}

// Text is a string field that tolerates any other type by decoding as empty.
type Text string

func (t *Text) UnmarshalJSON(data []byte) error {
	var s string
	if json.Unmarshal(data, &s) != nil {
		s = ""
	}
	*t = Text(s)
	return nil
}

// Status is a non-2xx reply.
type Status int

func (s Status) Error() string { return fmt.Sprintf("unexpected HTTP status %d", int(s)) }
