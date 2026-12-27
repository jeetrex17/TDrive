package file

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"TDrive/backend/tgclient"
)

// Trigger a write between journal creation and the first outgoing byte.
// Modification time is deliberately restored to the recorded value.
func TestFreshUploadRechecksChangedSourceBeforeSend(t *testing.T) {
	svc, _, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 4
	path := writeTempFile(t, "abcdefgh")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	var changed bool
	svc.Events = uploadEventFunc(func(event string, args ...any) {
		if event != "resumable_upload_changed" || changed {
			return
		}
		changed = true
		if err := os.WriteFile(path, []byte("abcdefg!"), 0o600); err != nil {
			t.Error(err)
		}
		if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
			t.Error(err)
		}
	})
	_, err = svc.Upload(t.Context(), personalChannelID, []string{path}, []string{""}, false)
	if !changed || err == nil {
		t.Fatalf("mutation applied = %t, upload err = %v", changed, err)
	}
	if len(fake.SentFiles()) != 0 || len(fake.SentControls()) != 0 {
		t.Fatal("sent content after a change between hashing and upload")
	}
	jobs, err := svc.ListResumableUploads(t.Context(), personalChannelID)
	if err != nil || len(jobs) != 1 || jobs[0].Status != resumeNeedsFile {
		t.Fatalf("jobs = %+v, err = %v", jobs, err)
	}
}

func TestResumableUploadProgressWaitsForPublication(t *testing.T) {
	svc, _, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 4
	path := writeTempFile(t, "abcdefgh")
	var finished int
	svc.Events = uploadEventFunc(func(event string, args ...any) {
		if event == "upload_progress" && args[1].(float64) == 100 {
			finished++
			if len(fake.SentControls()) == 0 {
				t.Error("reached 100% before publishing the manifest")
			}
		}
	})
	files, err := svc.Upload(t.Context(), personalChannelID, []string{path}, []string{""}, false)
	if err != nil || len(files) != 1 || finished != 1 {
		t.Fatalf("uploaded %d files, got %d completion ticks, err = %v", len(files), finished, err)
	}
}

func TestOnlyExplicitResumeAcceptsEquivalentReplacement(t *testing.T) {
	svc, _, _, actor := newTestService(t)
	path := writeTempFile(t, "abcdefgh")
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	plan := uploadPartPlan{partSize: 4, partCount: 2}
	peer := tgclient.InputPeer{ChannelID: personalChannelID, AccessHash: 99}
	job, err := svc.createUploadJob(t.Context(), f, "same.bin", "", 8, personalChannelID, *actor, plan, peer)
	if err != nil {
		t.Fatal(err)
	}
	// Model a path swap without renaming a file held open on Windows.
	replacement := writeTempFile(t, "abcdefgh")
	job.Path = replacement
	if _, err := job.verifyUploadSource(t.Context(), f); err == nil {
		t.Fatal("accepted a different file during a fresh upload")
	}
	rechecked := false
	ctx := WithUploadTiming(t.Context(), func(stage string, _ time.Duration) {
		if stage == "source_recheck" {
			rechecked = true
		}
	})
	if _, err := svc.ResumeUpload(ctx, personalChannelID, job.ID, replacement); err != nil || !rechecked {
		t.Fatalf("resume rechecked = %t, err = %v", rechecked, err)
	}
}

func TestFreshUploadRechecksRecentlyWrittenSource(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	svc.MaxUploadBytes = 4
	path := writeTempFile(t, "abcdefghijkl")
	now := time.Now()
	svc.Now = func() time.Time { return now }
	svc.Events = uploadEventFunc(func(event string, _ ...any) {
		if event == "resumable_upload_changed" {
			// Simulate long hashing and a slow history lookup. Neither
			// makes a same-clock-tick edit at scan start detectable.
			now = now.Add(time.Minute)
		}
	})
	rechecked := false
	ctx := WithUploadTiming(t.Context(), func(stage string, _ time.Duration) {
		if stage == "source_recheck" {
			rechecked = true
		}
	})
	if _, err := svc.Upload(ctx, personalChannelID, []string{path}, []string{""}, false); err != nil {
		t.Fatal(err)
	}
	if !rechecked {
		t.Fatal("skipped content verification for a file within the timestamp collision window")
	}
}

func TestFreshUploadHashPasses(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	svc.MaxUploadBytes = 4
	path := writeTempFile(t, "abcdefghijkl")
	now := time.Now().Add(time.Minute)
	svc.Now = func() time.Time { return now }
	counts := make(map[string]int)
	ctx := WithUploadTiming(t.Context(), func(stage string, elapsed time.Duration) {
		counts[stage]++
	})
	if _, err := svc.Upload(ctx, personalChannelID, []string{path}, []string{""}, false); err != nil {
		t.Fatal(err)
	}
	if counts["source_hash"] != 1 || counts["source_verify"] != 1 || counts["transfer"] != 3 {
		t.Fatalf("missing hash or transfer timing: %v", counts)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	wantRecheck := 1
	if uploadChangeTime(info).Nanosecond() != 0 {
		wantRecheck = 0
	}
	if counts["source_recheck"] != wantRecheck {
		t.Fatalf("fresh preflight rechecks = %d, want %d", counts["source_recheck"], wantRecheck)
	}
}

func TestResumableUploadVerifiesAlreadySentSourceAgainBeforeManifest(t *testing.T) {
	svc, _, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 4
	path := writeTempFile(t, "abcdefgh")
	svc.afterVisiblePartSend = func(i int, _ int64) {
		if i == 1 {
			if err := os.WriteFile(path, []byte("!bcdefgh"), 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	_, err := svc.Upload(t.Context(), personalChannelID, []string{path}, []string{""}, false)
	if err == nil || len(fake.SentFiles()) != 2 || len(fake.SentControls()) != 0 {
		t.Fatalf("parts = %d, manifests = %d, err = %v", len(fake.SentFiles()), len(fake.SentControls()), err)
	}
	jobs, err := svc.ListResumableUploads(t.Context(), personalChannelID)
	if err != nil || len(jobs) != 1 || jobs[0].Status != resumeRestartRequired {
		t.Fatalf("jobs = %+v, err = %v", jobs, err)
	}
}

// Keep SQLite, the hash passes and the upload reader in the benchmark, but
// discard the payload so the fake never retains the file in memory.
type localUploadSink struct {
	*tgclient.Fake
	firstSend time.Time
}

func (s *localUploadSink) SendFileWithRandomID(ctx context.Context, peer tgclient.InputPeer, r io.Reader, name, caption string, size int64, progress func(int64, int64), randomID int64) (tgclient.SendFileResult, error) {
	if s.firstSend.IsZero() {
		s.firstSend = time.Now()
	}
	n, err := io.Copy(io.Discard, r)
	if err != nil {
		return tgclient.SendFileResult{}, err
	}
	if n != size {
		return tgclient.SendFileResult{}, io.ErrUnexpectedEOF
	}
	return s.Fake.SendFileWithRandomID(ctx, peer, nil, name, caption, size, nil, randomID)
}

func BenchmarkResumableUploadLocal(b *testing.B) {
	const size = 16 << 20
	svc, _, fake, _ := newTestService(b)
	svc.MaxUploadBytes = size / 4
	sink := &localUploadSink{Fake: fake}
	svc.TG = sink
	path := writeTempNamedFile(b, "synthetic.bin", bigBody(size))
	// Model a previously saved file, outside the change-time collision window.
	now := time.Now().Add(time.Minute)
	svc.Now = func() time.Time { return now }
	b.SetBytes(size)
	var prep time.Duration
	for b.Loop() {
		sink.firstSend = time.Time{}
		start := time.Now()
		files, err := svc.Upload(b.Context(), personalChannelID, []string{path}, []string{""}, false)
		if err != nil || len(files) != 1 || files[0].Size != size {
			b.Fatalf("unexpected files %+v, err = %v", files, err)
		}
		prep += sink.firstSend.Sub(start)
	}
	b.ReportMetric(float64(prep.Microseconds())/float64(b.N), "us/first-send")
}
