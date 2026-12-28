package publicjobresolver

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type BoardQuestion struct {
	Label   string
	Choices []string
	OnSite  bool
}
type BoardForm struct {
	Questions       []BoardQuestion
	AdditionalSteps bool
}

var boardPath = regexp.MustCompile(`^/([a-zA-Z0-9_-]{1,80})/jobs/([1-9][0-9]{0,17})/?$`)

func greenhouseIdentity(link string) (string, string) {
	u, e := url.Parse(link)
	if e != nil || len(link) > MaxURLChars || u.User != nil || u.Scheme != "https" || u.Host != "job-boards.greenhouse.io" && u.Host != "boards.greenhouse.io" {
		return "", ""
	}
	m := boardPath.FindStringSubmatch(u.EscapedPath())
	if m == nil {
		return "", ""
	}
	return m[1], m[2]
}

// GreenhouseKey treats the old and new board domains and tracking variants
// as the same job. Keep the original link for the applicant.
func GreenhouseKey(link string) string {
	board, id := greenhouseIdentity(link)
	if id == "" {
		return ""
	}
	return "greenhouse:" + strings.ToLower(board) + ":" + id
}
func IsGreenhouse(link string) bool { return GreenhouseKey(link) != "" }

// GreenhouseForm makes one GET to a fixed provider host. The saved link's
// query, host, scheme, fragment and any redirect never become request inputs.
func GreenhouseForm(ctx context.Context, link string) (BoardForm, error) {
	return greenhouseTransport().greenhouse(ctx, link)
}

func greenhouseTransport() transport {
	return transport{lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}, one: pinnedResponse}
}

func (t transport) greenhouse(parent context.Context, link string) (BoardForm, error) {
	board, id := greenhouseIdentity(link)
	if board == "" {
		return BoardForm{}, failure("URL_REJECTED", "url_policy")
	}
	raw, err := t.boardRequest(parent, board, "/"+id+"?questions=true")
	if err != nil {
		return BoardForm{}, err
	}
	return parseBoardForm(raw, id)
}

// Only closed, provider-specific callers select the path suffix.
func (t transport) boardRequest(parent context.Context, board, suffix string) ([]byte, error) {
	if !boardToken.MatchString(board) {
		return nil, failure("URL_REJECTED", "url_policy")
	}
	ctx, cancel := context.WithTimeout(parent, 7*time.Second)
	defer cancel()
	x, e := t.resolve(ctx, "https://boards-api.greenhouse.io/v1/boards/"+board+"/jobs"+suffix, "")
	if e != nil {
		return nil, e
	}
	x.jsonBoard = true
	r, closeBody, e := t.one(ctx, x, x.addresses[0])
	if e != nil {
		return nil, e
	}
	if closeBody == nil {
		return nil, failure("FAILED", "http")
	}
	defer closeBody()
	invalid := failure("BOARD_UNAVAILABLE", "response")
	if r == nil || r.StatusCode != 200 || r.Body == nil || r.ContentLength > MaxResponseBytes {
		return nil, invalid
	}
	media, params, err := mime.ParseMediaType(joinedHeader(r.Header, "Content-Type"))
	enc := joinedHeader(r.Header, "Content-Encoding")
	if err != nil || media != "application/json" || params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8") || enc != "" && enc != "identity" {
		return nil, invalid
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxResponseBytes+1))
	if err != nil || ctx.Err() != nil || len(raw) > MaxResponseBytes || !utf8.Valid(raw) {
		return nil, invalid
	}
	return raw, nil
}

type boardQuestion struct {
	Label    string `json:"label"`
	Required *bool  `json:"required"`
	Fields   []struct {
		Type   string `json:"type"`
		Values []struct {
			Label string `json:"label"`
		} `json:"values"`
	} `json:"fields"`
}

func parseBoardForm(raw []byte, expected string) (BoardForm, error) {
	var job struct {
		ID           json.Number       `json:"id"`
		Questions    []boardQuestion   `json:"questions"`
		Location     []boardQuestion   `json:"location_questions"`
		Compliance   []json.RawMessage `json:"compliance"`
		Demographics json.RawMessage   `json:"demographic_questions"`
		Consent      []json.RawMessage `json:"data_compliance"`
	}
	invalid := failure("BOARD_INVALID", "response")
	if json.Unmarshal(raw, &job) != nil || job.ID.String() != expected || len(job.Questions) == 0 || len(job.Questions)+len(job.Location) > 100 {
		return BoardForm{}, invalid
	}
	out := BoardForm{AdditionalSteps: len(job.Consent)+len(job.Demographics)+len(job.Compliance) > 0}
	budget := 32000
	for _, q := range append(job.Questions, job.Location...) {
		if q.Required == nil || strings.TrimSpace(q.Label) == "" || len(q.Label) > 1200 || len(q.Fields) == 0 {
			return BoardForm{}, invalid
		}
		if !*q.Required {
			continue
		}
		budget -= len(q.Label)
		p := BoardQuestion{Label: strings.TrimSpace(q.Label)}
		if len(q.Fields) > 1 {
			p.OnSite = true
		} else {
			switch f := q.Fields[0]; f.Type {
			case "input_text", "textarea", "input_email", "input_tel":
			case "multi_value_single_select":
				if len(f.Values) == 0 || len(f.Values) > 40 {
					p.OnSite = true
					break
				}
				for _, v := range f.Values {
					if len(v.Label) > 200 || strings.TrimSpace(v.Label) == "" {
						return BoardForm{}, invalid
					}
					budget -= len(v.Label)
					p.Choices = append(p.Choices, v.Label)
				}
			default:
				p.OnSite = true
			}
		}
		if budget < 0 || len(out.Questions) >= 40 {
			return BoardForm{}, invalid
		}
		out.Questions = append(out.Questions, p)
	}
	return out, nil
}
