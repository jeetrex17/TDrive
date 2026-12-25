package mountdav

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	fileservice "TDrive/backend/services/file"
)

// quotaPropfindResponse is the part of a multistatus reply these tests read.
// The fields are pointers so an absent property is told apart from a zero.
type quotaPropfindResponse struct {
	Responses []struct {
		Propstat []struct {
			Prop struct {
				Available *int64 `xml:"quota-available-bytes"`
				Used      *int64 `xml:"quota-used-bytes"`
			} `xml:"prop"`
			Status string `xml:"status"`
		} `xml:"propstat"`
	} `xml:"response"`
}

func propfindQuota(t *testing.T, handler http.Handler, target string) quotaPropfindResponse {
	t.Helper()
	body := `<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><D:quota-available-bytes/><D:quota-used-bytes/></D:prop></D:propfind>`
	request := trustedRequest("PROPFIND", target, strings.NewReader(body))
	request.Header.Set("Depth", "0")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusMultiStatus {
		t.Fatalf("PROPFIND %s status = %d, want %d; body=%q", target, recorder.Code, http.StatusMultiStatus, recorder.Body.String())
	}
	var response quotaPropfindResponse
	if err := xml.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("PROPFIND %s body is not a multistatus reply: %v; body=%q", target, err, recorder.Body.String())
	}
	return response
}

// TestPropfindAdvertisesQuotaOnTheRootCollectionOnly pins the RFC 4331
// properties macOS reads at mount time. Without them Finder treats the volume
// as full and refuses large copies before any byte reaches the server. The
// advertised space is the file service's largest upload, and only the
// collection that stands for the volume carries it.
func TestPropfindAdvertisesQuotaOnTheRootCollectionOnly(t *testing.T) {
	handler := newPropfindTestHandler(testFS(t, nil).fs)

	root := propfindQuota(t, handler, testCapability+"/")
	if len(root.Responses) != 1 || len(root.Responses[0].Propstat) != 1 {
		t.Fatalf("root PROPFIND returned %d responses, want one with one propstat", len(root.Responses))
	}
	propstat := root.Responses[0].Propstat[0]
	if propstat.Status != "HTTP/1.1 200 OK" {
		t.Fatalf("root quota propstat status = %q, want 200 OK", propstat.Status)
	}
	if propstat.Prop.Available == nil || *propstat.Prop.Available != fileservice.LargeFileMaxBytes {
		t.Fatalf("root quota-available-bytes = %v, want the file service's largest upload (%d)", propstat.Prop.Available, fileservice.LargeFileMaxBytes)
	}
	if propstat.Prop.Used == nil || *propstat.Prop.Used != 0 {
		t.Fatalf("root quota-used-bytes = %v, want 0", propstat.Prop.Used)
	}

	// A named property the resource does not have is listed under a 404
	// propstat, so the status is what tells "absent" from "present and zero".
	docs := propfindQuota(t, handler, testCapability+"/Docs/")
	for _, response := range docs.Responses {
		for _, propstat := range response.Propstat {
			if (propstat.Prop.Available != nil || propstat.Prop.Used != nil) && strings.Contains(propstat.Status, "200") {
				t.Fatalf("a folder below the root advertises quota properties: available=%v used=%v status=%q", propstat.Prop.Available, propstat.Prop.Used, propstat.Status)
			}
		}
	}
}
