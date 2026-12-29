package daily

import (
	"net"
	"net/url"
	urlpath "path"
	"regexp"
	"strings"

	"careerhub.local/backend/internal/discovery/publicjobresolver"
)

var publicJobHost = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
var postingNumber = regexp.MustCompile(`^[A-Za-z0-9_-]{1,90}$`)

// A link is data for an attended browser, never a fetch target for the
// service. Drop tracking parameters. Do not export signed URLs, fragments
// carrying state, credentials, local hosts or ambiguous job identities.
func browserURL(link string) string {
	u, e := url.Parse(link)
	if e != nil || !plain(link, 2048) || u.Scheme != "https" || u.User != nil || u.Opaque != "" ||
		u.Host != u.Hostname() || u.RawPath != "" || strings.ContainsAny(u.Path, "\\%") ||
		u.Path == "" || u.Path == "/" || u.Fragment != "" && u.Fragment != "application" && u.Fragment != "apply" {
		return ""
	}
	host := strings.ToLower(u.Host)
	if len(host) > 253 || !publicJobHost.MatchString(host) || net.ParseIP(host) != nil ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
		return ""
	}
	u.Host = host
	u.Path = strings.TrimSuffix(u.Path, "/")
	if urlpath.Clean(u.Path) != u.Path {
		return ""
	}
	query, e := url.ParseQuery(u.RawQuery)
	if e != nil {
		return ""
	}
	for k, v := range query {
		lower := strings.ToLower(k)
		if strings.HasPrefix(lower, "utm_") || lower == "gh_src" || lower == "ref" || lower == "source" ||
			lower == "lever-source" || lower == "lever-origin" || lower == "ashby_jid" && host == "jobs.ashbyhq.com" {
			query.Del(k)
			continue
		}
		switch lower {
		case "id", "jobid", "job_id", "gh_jid", "jid":
			if len(v) != 1 || !postingNumber.MatchString(v[0]) {
				return ""
			}
		default:
			return ""
		}
	}
	u.RawQuery = query.Encode()
	u.Fragment, u.RawFragment, u.ForceQuery = "", "", false
	return u.String()
}

func browserKey(link string) string {
	link = browserURL(link)
	if link == "" {
		return ""
	}
	if key := publicjobresolver.GreenhouseKey(link); key != "" {
		return key
	}
	u, _ := url.Parse(link)
	// Normalize only known suffixes on a specific posting, never a whole
	// origin or an applicant-specific session link.
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(parts) == 3 && ((u.Host == "jobs.lever.co" || u.Host == "jobs.eu.lever.co") && parts[2] == "apply" ||
		u.Host == "jobs.ashbyhq.com" && parts[2] == "application") {
		u.Path = "/" + strings.Join(parts[:2], "/")
	}
	return u.String()
}
