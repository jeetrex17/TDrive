package app

import (
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Google Drive share links open a preview page, not the file. Link import
// turns a public file link into Drive's download address and, when Drive
// answers with its "can't scan this file for viruses" page, follows the
// page's own download form once.

const linkDrivePageMaxBytes = 512 << 10

var (
	errLinkDriveFolder  = errors.New("this is a Google Drive folder link; open the folder and copy the link of each file")
	errLinkDrivePrivate = errors.New("Google Drive did not return the file; make sure it is shared with \"Anyone with the link\"")
	errLinkDriveQuota   = errors.New("Google Drive is not allowing downloads of this file right now because too many people downloaded it recently; try again later")

	// linkDriveDownloadBase is Drive's download host; tests point it at a
	// local server.
	linkDriveDownloadBase = url.URL{Scheme: "https", Host: "drive.usercontent.google.com"}

	linkDriveID    = regexp.MustCompile(`^[A-Za-z0-9_-]{10,200}$`)
	linkDriveParam = regexp.MustCompile(`^[A-Za-z0-9_:.=-]{1,300}$`)

	linkDriveForm   = regexp.MustCompile(`(?is)<form\b[^>]*\bid\s*=\s*["']download-form["'][^>]*>(.*?)</form>`)
	linkDriveAction = regexp.MustCompile(`(?is)\baction\s*=\s*["']([^"']+)["']`)
	linkDriveInput  = regexp.MustCompile(`(?is)<input\b[^>]*>`)
	linkDriveName   = regexp.MustCompile(`(?is)\bname\s*=\s*["']([^"']*)["']`)
	linkDriveValue  = regexp.MustCompile(`(?is)\bvalue\s*=\s*["']([^"']*)["']`)
	linkDriveAnchor = regexp.MustCompile(`(?is)<a\b[^>]*\bid\s*=\s*["']uc-download-link["'][^>]*\bhref\s*=\s*["']([^"']+)["']`)
)

// googleDriveLink returns Drive's download address for a public Drive file
// link. ok is false for every other link, which is then downloaded as is.
// A folder link is an error: only files can be imported.
func googleDriveLink(u *url.URL) (direct *url.URL, ok bool, err error) {
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host != "drive.google.com" && host != "docs.google.com" && host != linkDriveDownloadBase.Hostname() {
		return nil, false, nil
	}
	segments := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	// Drop the account and workspace prefixes (/u/1/..., /a/<domain>/...,
	// /file/u/0/d/<id>).
	for len(segments) >= 2 && (segments[0] == "a" || (segments[0] == "u" && isLinkDigits(segments[1]))) {
		segments = segments[2:]
	}
	if len(segments) >= 5 && segments[1] == "u" && isLinkDigits(segments[2]) && segments[3] == "d" {
		segments = append([]string{segments[0], "d"}, segments[4:]...)
	}
	if len(segments) >= 1 && segments[0] == "drive" {
		segments = segments[1:]
		for len(segments) >= 2 && segments[0] == "u" && isLinkDigits(segments[1]) {
			segments = segments[2:]
		}
	}
	if host == "drive.google.com" && len(segments) >= 2 && segments[0] == "folders" {
		return nil, false, errLinkDriveFolder
	}
	id := ""
	switch {
	case host == "drive.google.com" && len(segments) >= 3 && segments[0] == "file" && segments[1] == "d":
		id = segments[2]
	case len(segments) == 1 && (segments[0] == "open" || segments[0] == "uc" || segments[0] == "download"):
		id = u.Query().Get("id")
	}
	if !linkDriveID.MatchString(id) {
		return nil, false, nil
	}
	query := url.Values{}
	query.Set("id", id)
	query.Set("export", "download")
	// confirm=t skips the virus-scan page for most files.
	query.Set("confirm", "t")
	for _, key := range []string{"resourcekey", "confirm", "uuid", "at"} {
		if value := u.Query().Get(key); value != "" && linkDriveParam.MatchString(value) {
			query.Set(key, value)
		}
	}
	base := linkDriveDownloadBase
	return &url.URL{Scheme: base.Scheme, Host: base.Host, Path: "/download", RawQuery: query.Encode()}, true, nil
}

func isLinkDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// googleDriveNextURL reads the web page Drive answered with instead of the
// file. The virus-scan page gives the confirmed download address; the quota
// page and every other page (sign-in, not found) become a clear error.
func googleDriveNextURL(resp *http.Response, requested *url.URL) (*url.URL, error) {
	body, err := io.ReadAll(io.LimitReader(resp.Body, linkDrivePageMaxBytes))
	if err != nil {
		return nil, errLinkDrivePrivate
	}
	page := requested
	if resp.Request != nil && resp.Request.URL != nil {
		page = resp.Request.URL
	}
	text := string(body)
	lower := strings.ToLower(text)
	if strings.Contains(lower, "quota exceeded") || strings.Contains(lower, "too many users have viewed or downloaded this file") {
		return nil, errLinkDriveQuota
	}
	if form := linkDriveForm.FindStringSubmatch(text); form != nil {
		action := linkDriveAction.FindStringSubmatch(form[0])
		if action == nil {
			return nil, errLinkDrivePrivate
		}
		target, err := linkDriveTarget(page, html.UnescapeString(action[1]))
		if err != nil {
			return nil, errLinkDrivePrivate
		}
		query := target.Query()
		for _, input := range linkDriveInput.FindAllString(form[1], -1) {
			name := linkDriveName.FindStringSubmatch(input)
			if name == nil || name[1] == "" {
				continue
			}
			value := ""
			if match := linkDriveValue.FindStringSubmatch(input); match != nil {
				value = html.UnescapeString(match[1])
			}
			query.Set(html.UnescapeString(name[1]), value)
		}
		target.RawQuery = query.Encode()
		if !linkDriveID.MatchString(query.Get("id")) {
			return nil, errLinkDrivePrivate
		}
		return target, nil
	}
	if anchor := linkDriveAnchor.FindStringSubmatch(text); anchor != nil {
		target, err := linkDriveTarget(page, html.UnescapeString(anchor[1]))
		if err == nil && linkDriveID.MatchString(target.Query().Get("id")) {
			return target, nil
		}
	}
	return nil, errLinkDrivePrivate
}

// linkDriveTarget resolves a form action or link from a Drive page and only
// accepts Drive's own download hosts over https.
func linkDriveTarget(page *url.URL, raw string) (*url.URL, error) {
	reference, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	target := page.ResolveReference(reference)
	host := strings.ToLower(target.Host)
	allowed := target.Scheme == "https" && (host == "drive.usercontent.google.com" || host == "drive.google.com")
	if target.Scheme == linkDriveDownloadBase.Scheme && host == strings.ToLower(linkDriveDownloadBase.Host) {
		allowed = true
	}
	if !allowed || target.User != nil {
		return nil, errors.New("unexpected Google Drive download address")
	}
	target.Fragment = ""
	return target, nil
}
