package agentmaterials

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"careerhub.local/backend/internal/agent/browserapply"
)

func (c *Client) browser(ctx context.Context, r Request) ([]byte, *Error) {
	var in browserapply.Request
	if r.JobID != "" || r.Kind != "" || r.FileFormat != "" || r.ExpectedRevision != 0 || r.Approve || r.Preparation != nil ||
		r.Context != nil || r.Analysis != nil || r.Submission != nil || r.Vocabulary != nil ||
		len(r.Payload) > browserapply.MaxBody || !utf8.Valid(r.Payload) || json.Unmarshal(r.Payload, &in) != nil ||
		(r.Command == browserapply.Remember && !in.Confirmed) {
		return nil, problem("AGENT_BROWSER_INVALID")
	}
	in.Command = r.Command
	token, e := c.sessionFor(ctx, browserapply.Capability)
	if e != nil {
		return nil, e
	}
	raw, e := c.request(ctx, "POST", "/api/agent/"+r.Command, token, r.Payload, browserapply.MaxReply)
	if e != nil {
		return nil, e
	}
	var reply browserapply.Reply
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&reply) != nil || !validBrowserReply(in, reply) {
		return nil, problem("AGENT_BROWSER_RESPONSE_INVALID")
	}
	// Only the checked, typed result can be printed. A remember receipt
	// contains neither the user's entry nor any other item from the bank.
	result, _ := json.Marshal(reply)
	return result, nil
}

func validBrowserReply(in browserapply.Request, out browserapply.Reply) bool {
	if out.Schema != 1 || out.Command != in.Command {
		return false
	}
	if in.Command != browserapply.Queue && (len(out.Items) > 0 || out.NextOffset != 0) ||
		in.Command != browserapply.Form && len(out.Fields) > 0 {
		return false
	}
	if in.Command == browserapply.Remember {
		return out.JobID == "" && out.Remaining == nil && (out.Result == "remembered" || out.Result == "unchanged")
	}
	if out.Remaining == nil || *out.Remaining < 0 {
		return false
	}
	if in.Command == browserapply.Queue {
		if out.Result != "ok" || out.JobID != "" || len(out.Items) > 50 || (out.NextOffset != 0 && out.NextOffset != in.Offset+50) {
			return false
		}
		for _, item := range out.Items {
			if !strings.HasPrefix(item.URL, "https://") {
				return false
			}
			switch item.Source {
			case "email":
				if !in.IncludeEmail || item.JobID != "" || item.Status != "read_posting" {
					return false
				}
			case "daily", "saved":
				if item.JobID == "" {
					return false
				}
			default:
				return false
			}
		}
		return true
	}
	if out.JobID == "" || in.JobID != "" && out.JobID != in.JobID {
		return false
	}
	if out.Result != "review" && out.Result != "ready" {
		return in.Command == browserapply.Start && out.Result == "blocked"
	}
	if in.Command == browserapply.Start {
		return true
	}
	if len(in.Fields) == 0 || len(out.Fields) != len(in.Fields) {
		return false
	}
	for i, field := range out.Fields {
		if field.Index != i+1 {
			return false
		}
		switch field.Action {
		case "fill":
			if field.Value == "" || in.Fields[i].Kind == "manual" ||
				field.Source != "profile" && field.Source != "saved" && field.Source != "you" ||
				len(in.Fields[i].Choices) > 0 && !slices.Contains(in.Fields[i].Choices, field.Value) {
				return false
			}
		case "on_site", "review":
			if field.Value != "" || field.Source != "" {
				return false
			}
		default:
			return false
		}
	}
	return true
}
