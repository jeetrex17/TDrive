package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

const testDriveID = "1F-xvZEnQHGYVhe_5mUfPyy9vsgP5YNTo"

func TestGoogleDriveLinkRecognisesFileLinks(t *testing.T) {
	for _, raw := range []string{
		"https://drive.google.com/file/d/" + testDriveID + "/view?usp=sharing",
		"https://drive.google.com/file/u/0/d/" + testDriveID + "/view?usp=drive_link",
		"https://drive.google.com/u/1/file/d/" + testDriveID + "/view",
		"https://drive.google.com/open?id=" + testDriveID,
		"https://drive.google.com/uc?id=" + testDriveID + "&export=download",
		"https://drive.usercontent.google.com/download?id=" + testDriveID + "&export=download",
		"https://docs.google.com/uc?export=download&id=" + testDriveID,
	} {
		u, _ := url.Parse(raw)
		direct, ok, err := googleDriveLink(u)
		if err != nil || !ok {
			t.Fatalf("%s: ok=%v err=%v", raw, ok, err)
		}
		if direct.Host != "drive.usercontent.google.com" || direct.Query().Get("id") != testDriveID || direct.Query().Get("confirm") != "t" {
			t.Fatalf("%s -> %s", raw, direct)
		}
	}
	u, _ := url.Parse("https://drive.google.com/file/d/" + testDriveID + "/view?resourcekey=0-abcDEF")
	if direct, _, _ := googleDriveLink(u); direct.Query().Get("resourcekey") != "0-abcDEF" {
		t.Fatalf("resource key dropped: %s", direct)
	}
	for _, raw := range []string{"https://example.com/file/d/" + testDriveID, "https://drive.google.com/file/d/short/view", "https://docs.google.com/document/d/" + testDriveID + "/edit"} {
		u, _ := url.Parse(raw)
		if _, ok, err := googleDriveLink(u); ok || err != nil {
			t.Fatalf("%s: ok=%v err=%v, want untouched", raw, ok, err)
		}
	}
	for _, raw := range []string{"https://drive.google.com/drive/folders/" + testDriveID + "?usp=sharing", "https://drive.google.com/drive/u/0/folders/" + testDriveID} {
		u, _ := url.Parse(raw)
		if _, _, err := googleDriveLink(u); !errors.Is(err, errLinkDriveFolder) {
			t.Fatalf("%s: err=%v, want the folder error", raw, err)
		}
	}
}

// fakeDrive serves Drive's download endpoint: page() answers the first,
// unconfirmed request; a request carrying uuid=u1 gets the file.
func fakeDrive(t *testing.T, page func(base string) (int, string)) string {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/download" || r.URL.Query().Get("id") != testDriveID {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("uuid") == "u1" {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Content-Disposition", `attachment; filename="holiday.jpg"`)
			_, _ = w.Write([]byte("jpeg bytes"))
			return
		}
		status, body := page(server.URL)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	before := linkDriveDownloadBase
	linkDriveDownloadBase = url.URL{Scheme: base.Scheme, Host: base.Host}
	t.Cleanup(func() { linkDriveDownloadBase = before })
	return "https://drive.google.com/file/d/" + testDriveID + "/view?usp=sharing"
}

func TestLinkDownloaderFollowsDriveVirusScanPage(t *testing.T) {
	link := fakeDrive(t, func(base string) (int, string) {
		return http.StatusOK, fmt.Sprintf(`<html><body><p>Google Drive can't scan this file for viruses.</p>
<form id="download-form" action="%s/download" method="get">
<input type="hidden" name="id" value="%s"><input type="hidden" name="export" value="download">
<input type="hidden" name="confirm" value="t"><input type="hidden" name="uuid" value="u1">
<input type="submit" value="Download anyway"></form></body></html>`, base, testDriveID)
	})
	d, _ := testLinkDownloader(t)
	path, err := d.download(context.Background(), 0, 1, link)
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(path); got != "holiday.jpg" {
		t.Fatalf("name = %q", got)
	}
	if data, _ := os.ReadFile(path); string(data) != "jpeg bytes" {
		t.Fatalf("content = %q", data)
	}
}

func TestLinkDownloaderExplainsDrivePagesThatAreNotTheFile(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   error
	}{
		"quota":   {http.StatusOK, `<title>Google Drive - Quota exceeded</title><p>Too many users have viewed or downloaded this file recently.</p>`, errLinkDriveQuota},
		"sign-in": {http.StatusOK, `<title>Google Drive - Sign in</title><p>You need access</p>`, errLinkDrivePrivate},
		"missing": {http.StatusNotFound, `<title>Not Found</title>`, errLinkDrivePrivate},
		"foreign": {http.StatusOK, `<form id="download-form" action="https://evil.example/download"><input name="id" value="` + testDriveID + `"></form>`, errLinkDrivePrivate},
	} {
		t.Run(name, func(t *testing.T) {
			link := fakeDrive(t, func(string) (int, string) { return tc.status, tc.body })
			d, _ := testLinkDownloader(t)
			if _, err := d.download(context.Background(), 0, 1, link); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			assertNoStagingLeft(t, d.root)
		})
	}
}

func TestLinkDownloaderRefusesDriveFolders(t *testing.T) {
	d, _ := testLinkDownloader(t)
	if _, err := d.download(context.Background(), 0, 1, "https://drive.google.com/drive/folders/"+testDriveID); !errors.Is(err, errLinkDriveFolder) {
		t.Fatalf("err = %v", err)
	}
}
