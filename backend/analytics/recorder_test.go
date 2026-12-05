package analytics

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) (*Recorder, *time.Time, <-chan snapshot) {
	t.Helper()
	out := make(chan snapshot, 20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var report snapshot
		decoder := json.NewDecoder(req.Body)
		decoder.DisallowUnknownFields()
		if req.Method != http.MethodPost || req.URL.Path != "/v1/snapshot" || decoder.Decode(&report) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		out <- report
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	now := time.Date(2026, time.December, 5, 10, 0, 0, 0, time.UTC)
	recorder, err := Open(t.TempDir(), server.URL+"/v1/snapshot")
	if err != nil {
		t.Fatal(err)
	}
	recorder.now = func() time.Time { return now }
	return recorder, &now, out
}

func readReport(t *testing.T, out <-chan snapshot) snapshot {
	t.Helper()
	select {
	case got := <-out:
		return got
	default:
		t.Fatal("no report received")
		return snapshot{}
	}
}

func TestDisclosureGateAndPrivateProtocol(t *testing.T) {
	r, now, out := fixture(t)
	r.Active()
	r.Flush(t.Context())
	if len(out) != 0 {
		t.Fatal("undisclosed installation reported an action")
	}
	path := r.path
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("state before disclosure: %v", err)
	}
	r.Enable()
	r.Active()
	r.Feature(FeatureGallery)
	r.UploadOnce("private/path/customer.jpg", 1536*1024)
	r.UploadOnce("private/path/customer.jpg", 1536*1024)
	r.DownloadOnce("private download", 3, 3*1024*1024)
	r.Flush(t.Context())
	got := readReport(t, out)
	if !regexp.MustCompile(`^[a-f0-9]{32}$`).MatchString(got.Token) || got.Day != "2026-12-05" ||
		!got.Active || got.Uploads != 1 || got.UploadedMiB != 2 || got.Downloads != 3 || got.DownloadedMiB != 3 ||
		got.Features != FeatureGallery|FeatureUpload|FeatureDownload || got.Setup || got.Activated {
		t.Fatalf("unexpected report: %+v", got)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(onDisk), "customer.jpg") || strings.Contains(string(onDisk), "private download") {
		t.Fatalf("state retains raw local transfer keys, read error %v", err)
	}

	reopened, err := Open(filepath.Dir(path), r.endpoint)
	if err != nil {
		t.Fatal(err)
	}
	reopened.now = func() time.Time { return *now }
	reopened.Enable()
	reopened.UploadOnce("private/path/customer.jpg", 1536*1024)
	reopened.Flush(t.Context())
	if len(out) != 0 {
		t.Fatal("already acknowledged snapshot or live transfer key sent again")
	}
	*now = now.Add(24 * time.Hour)
	reopened.Active()
	reopened.Flush(t.Context())
	next := readReport(t, out)
	if got.Token == next.Token || next.Day != "2026-12-06" {
		t.Fatalf("expected daily token rotation, got %+v then %+v", got, next)
	}
}

func TestSetupActivationReturnAndUpgrade(t *testing.T) {
	r, now, out := fixture(t)
	r.Enable()
	r.Setup()
	r.RecordUpload(1, 8*1024*1024, true)
	r.Flush(t.Context())
	dayZero := readReport(t, out)
	if !dayZero.Setup || dayZero.Activated || dayZero.Features != FeaturePhotoBackup {
		t.Fatalf("automatic backup activated setup cohort: %+v", dayZero)
	}
	*now = now.Add(5 * time.Hour)
	r.Stream(60 * time.Second)
	r.Flush(t.Context())
	activated := readReport(t, out)
	if !activated.Setup || !activated.Activated || activated.Token != dayZero.Token {
		t.Fatalf("invalid activation update: %+v", activated)
	}
	*now = now.AddDate(0, 0, 6)
	r.Active()
	r.Flush(t.Context())
	if got := readReport(t, out); got.Returned {
		t.Fatalf("counted day 6 as day 7: %+v", got)
	}
	*now = now.AddDate(0, 0, 1)
	r.Active()
	r.Flush(t.Context())
	returned := readReport(t, out)
	if !returned.Active || !returned.Returned || returned.Token == activated.Token || returned.Activated || returned.Setup {
		t.Fatalf("bad Day 7 return: %+v", returned)
	}
	*now = now.AddDate(0, 0, 1)
	r.Active()
	r.Flush(t.Context())
	if got := readReport(t, out); got.Returned {
		t.Fatalf("counted day 8 as day 7: %+v", got)
	}
	upgraded, err := Open(t.TempDir(), r.endpoint, true)
	if err != nil {
		t.Fatal(err)
	}
	upgraded.now = func() time.Time { return *now }
	upgraded.Enable()
	upgraded.Setup()
	upgraded.RecordDownload(1, 512)
	upgraded.Flush(t.Context())
	if got := readReport(t, out); got.Setup || got.Activated {
		t.Fatalf("upgrade enrolled existing installation: %+v", got)
	}
}

func TestPlaybackSplitsMidnightAndCountsOverlappingIntervalsOnce(t *testing.T) {
	r, now, out := fixture(t)
	r.Enable()
	*now = time.Date(2026, time.December, 6, 0, 1, 0, 0, time.UTC)
	r.Play(now.Add(-2*time.Minute), *now)
	r.Play(now.Add(-90*time.Second), *now)
	r.Flush(t.Context())
	r.Flush(t.Context())
	first, next := readReport(t, out), readReport(t, out)
	if first.Day != "2026-12-05" || next.Day != "2026-12-06" || first.StreamedMinutes != 1 ||
		next.StreamedMinutes != 1 || !first.Active || next.Features != FeatureStreaming {
		t.Fatalf("bad split or duplicate playback: %+v %+v", first, next)
	}
}

func TestPlaybackCheckpointsAvoidWritingOnEveryCallback(t *testing.T) {
	r, now, _ := fixture(t)
	r.Enable()
	r.Stream(time.Second)
	initial, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Second)
	r.Stream(time.Second)
	current, err := os.ReadFile(r.path)
	if err != nil || string(current) != string(initial) {
		t.Fatalf("playback tick rewrote checkpoint: %v", err)
	}
	r.checkpointPlayback()
	state, err := readState(r.path)
	if err != nil || state.Days["2026-12-05"].Playback != 2*time.Second {
		t.Fatalf("dirty playback lost at checkpoint: %v, playback %v", err, state.Days["2026-12-05"].Playback)
	}
}

func TestFailedActivationReportDoesNotCreateRetainedCohort(t *testing.T) {
	r, now, out := fixture(t)
	failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failed.Close()
	endpoint := r.endpoint
	r.endpoint = failed.URL + "/v1/snapshot"
	r.Enable()
	r.Setup()
	r.Upload(1024)
	r.Flush(t.Context())
	*now = now.AddDate(0, 0, 7)
	r.endpoint = endpoint
	r.Active()
	r.Flush(t.Context())
	if got := readReport(t, out); got.Returned || !got.Active {
		t.Fatalf("unacknowledged activation counted as return: %+v", got)
	}
}

func TestTransportDoesNotFollowRedirect(t *testing.T) {
	r, _, out := fixture(t)
	endpoint := r.endpoint
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, endpoint, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	if got := r.client.Transport.(*http.Transport).Proxy; got != nil {
		t.Fatal("analytics inherits a proxy from the environment")
	}
	r.endpoint = redirect.URL + "/v1/snapshot"
	r.Enable()
	r.Active()
	r.Flush(t.Context())
	if len(out) != 0 {
		t.Fatal("collector redirect forwarded usage data")
	}
}

func TestFourAttemptsSurviveRestartAndLateSnapshotUsesNewBudget(t *testing.T) {
	r, now, out := fixture(t)
	r.Enable()
	for range 5 {
		r.RecordUpload(1, 1024, false)
		r.Flush(t.Context())
		*now = now.Add(2 * time.Hour)
	}
	if len(out) != 4 {
		t.Fatalf("got %d reports, want four daily attempts", len(out))
	}
	reopened, err := Open(filepath.Dir(r.path), r.endpoint)
	if err != nil {
		t.Fatal(err)
	}
	reopened.now = func() time.Time { return *now }
	reopened.Enable()
	reopened.Flush(t.Context())
	if len(out) != 4 {
		t.Fatal("restart reset attempt budget")
	}
	*now = now.AddDate(0, 0, 1)
	reopened.Flush(t.Context())
	if len(out) != 5 {
		t.Fatal("late dirty report was not sent against next day's attempt budget")
	}
}

func TestBlankEndpointNeverCreatesState(t *testing.T) {
	dir := t.TempDir()
	r, err := Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	r.Enable()
	r.Setup()
	r.Upload(42)
	r.Flush(t.Context())
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("disabled recorder created files: %v: %v", entries, err)
	}
}

func TestSnapshotSchemaContainsOnlyApprovedFields(t *testing.T) {
	data, err := json.Marshal(snapshot{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"version": float64(0), "day": "", "token": "", "sequence": float64(0), "active": false,
		"setup": false, "activated": false, "returned": false, "uploads": float64(0),
		"uploaded_mib": float64(0), "downloads": float64(0), "downloaded_mib": float64(0),
		"streamed_minutes": float64(0), "features": float64(0),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot fields: %v, expected %v", got, want)
	}
}
