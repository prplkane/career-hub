package publicjobresolver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var boardToken = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)

func ValidBoardToken(value string) bool { return boardToken.MatchString(value) }

type BoardPosting struct {
	ID, Title, Location, URL, Updated, Text, SHA256 string
}
type BoardListing struct {
	Jobs                  []BoardPosting
	Total, Invalid, Bytes int
}

// GreenhouseJobs uses the public GET endpoint without authentication. No
// general URL, third-party link, HTML resource or next-page token is fetched.
func GreenhouseJobs(ctx context.Context, token string) (BoardListing, error) {
	raw, err := greenhouseTransport().boardRequest(ctx, token, "?content=true")
	if err != nil {
		return BoardListing{}, err
	}
	return parseBoardListing(ctx, raw, token)
}

func parseBoardListing(ctx context.Context, raw []byte, token string) (BoardListing, error) {
	var response struct {
		Jobs []json.RawMessage `json:"jobs"`
		Meta struct {
			Total *int `json:"total"`
		} `json:"meta"`
	}
	bad := failure("BOARD_INVALID", "response")
	if len(raw) > MaxResponseBytes || !utf8.Valid(raw) || !ValidBoardToken(token) || json.Unmarshal(raw, &response) != nil || response.Jobs == nil || response.Meta.Total == nil || *response.Meta.Total != len(response.Jobs) || len(response.Jobs) > 2000 {
		return BoardListing{}, bad
	}
	listing := BoardListing{Total: len(response.Jobs), Bytes: len(raw)}
	seen := map[string]bool{}
	for _, record := range response.Jobs {
		if ctx.Err() != nil {
			return BoardListing{}, bad
		}
		var data struct {
			ID       json.Number `json:"id"`
			Title    string      `json:"title"`
			Content  string      `json:"content"`
			Updated  string      `json:"updated_at"`
			URL      string      `json:"absolute_url"`
			Location struct {
				Name string `json:"name"`
			} `json:"location"`
		}
		if json.Unmarshal(record, &data) != nil || data.ID == "" || seen[data.ID.String()] {
			return BoardListing{}, bad
		}
		seen[data.ID.String()] = true
		board, id := greenhouseIdentity(data.URL)
		title := strings.TrimSpace(data.Title)
		location := strings.TrimSpace(data.Location.Name)
		_, dateErr := time.Parse(time.RFC3339, data.Updated)
		if board != token || id != data.ID.String() || title == "" || len(title) > 500 || len(location) > 500 || strings.IndexFunc(title+location, unicode.IsControl) >= 0 || data.Updated != "" && dateErr != nil {
			listing.Invalid++
			continue
		}
		content := data.Content
		for range 2 {
			if strings.Contains(content, "<") {
				break
			}
			content = unescapeText(content)
		}
		parsed, e := parsePage(content, true)
		if e != nil {
			listing.Invalid++
			continue
		}
		text := normalizeSource(strings.Join(parsed.fragment.pieces, ""))
		if text == "" || len(text) > 500000 {
			listing.Invalid++
			continue
		}
		h := sha256.Sum256(record)
		listing.Jobs = append(listing.Jobs, BoardPosting{ID: id, Title: title, Location: location, URL: "https://job-boards.greenhouse.io/" + token + "/jobs/" + id, Updated: data.Updated, Text: text, SHA256: hex.EncodeToString(h[:])})
	}
	return listing, nil
}
