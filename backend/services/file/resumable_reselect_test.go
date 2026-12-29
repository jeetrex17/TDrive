package file

import (
	"context"
	"os"
	"testing"

	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

// Simulate a failure before the next send, leaving a real journal and part receipts.
func interruptReselectedUpload(t *testing.T, svc *Service, fake *tgclient.Fake, path string, confirmed int) ResumableUpload {
	t.Helper()
	svc.afterVisiblePartSend = func(index int, _ int64) {
		if index+1 == confirmed {
			fake.FailNextSend()
		}
	}
	defer func() { svc.afterVisiblePartSend = nil }()
	_, failures, err := svc.UploadWithFailures(t.Context(), personalChannelID, []string{path}, []string{""}, false)
	if err == nil || len(failures) != 1 || failures[0].Code != "resumable_upload" {
		t.Fatalf("interrupted upload failures = %+v, error = %v", failures, err)
	}
	jobs, err := svc.ListResumableUploads(t.Context(), personalChannelID)
	if err != nil || len(jobs) != 1 || jobs[0].ConfirmedBytes != int64(confirmed)*svc.MaxUploadBytes || jobs[0].Status != resumeUncertain {
		t.Fatalf("interrupted jobs = %+v, error = %v", jobs, err)
	}
	return jobs[0]
}

func TestMultipartReselectResumesOriginalJob(t *testing.T) {
	svc, db, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 1000
	path := writeTempNamedFile(t, "movie.mkv", bigBody(6800))
	job := interruptReselectedUpload(t, svc, fake, path, 6)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	// A mobile picker stages the same file at a different path on each selection.
	restarted := restartedUploadService(svc)
	replacement := writeTempNamedFile(t, "movie.mkv", bigBody(6800))
	files, failures, err := restarted.UploadWithFailures(t.Context(), personalChannelID, []string{replacement}, []string{""}, false)
	if err != nil || len(failures) != 0 || len(files) != 1 {
		t.Fatalf("reselect files = %+v, failures = %+v, error = %v", files, failures, err)
	}
	sent := fake.SentFiles()
	if len(sent) != 7 {
		t.Fatalf("sent %d parts, want 6 confirmed and only 1 new", len(sent))
	}
	last, err := projection.Parse(sent[6].Caption)
	if err != nil || last.UploadUUID != job.JobID || last.PartIndex != 6 || last.FileSize != 800 {
		t.Fatalf("resumed part = %+v, error = %v", last, err)
	}
	parts, err := projection.MultipartParts(db, personalChannelID, int64(files[0].MsgID))
	if err != nil || len(parts) != 7 {
		t.Fatalf("published parts = %+v, error = %v", parts, err)
	}
	for i, part := range parts {
		if part.MsgID != sent[i].MsgID {
			t.Fatalf("published part %d uses message %d, want %d", i, part.MsgID, sent[i].MsgID)
		}
	}
	if jobs, err := restarted.ListResumableUploads(t.Context(), personalChannelID); err != nil || len(jobs) != 0 {
		t.Fatalf("unfinished jobs = %+v, error = %v", jobs, err)
	}
}

func TestMultipartReselectKeepsDistinctUploadsSeparate(t *testing.T) {
	for _, change := range []string{"contents", "name", "parent", "channel", "namespace", "actor"} {
		t.Run(change, func(t *testing.T) {
			svc, db, fake, _ := newTestService(t)
			svc.MaxUploadBytes = 1000
			path := writeTempNamedFile(t, "movie.mkv", bigBody(2500))
			job := interruptReselectedUpload(t, svc, fake, path, 1)
			next := restartedUploadService(svc)
			channel, parent := personalChannelID, projection.RootParent
			switch change {
			case "contents":
				// The name, size and confirmed prefix all still match.
				body := bigBody(2500)
				body[2499] ^= 0xff
				path = writeTempNamedFile(t, "movie.mkv", body)
			case "name":
				path = writeTempNamedFile(t, "other.mkv", bigBody(2500))
			case "parent":
				id, err := testFolderCreator(db)(t.Context(), channel, "Other", projection.RootParent)
				if err != nil {
					t.Fatal(err)
				}
				parent = id
			case "channel":
				channel = sharedChannelID
				peer := tgclient.InputPeer{ChannelID: channel, AccessHash: 88}
				fake.SeedChannel(peer, "Shared")
				next.Peers = testPeerResolver{peer: peer}
			case "namespace":
				next.CacheNamespace = "other"
			case "actor":
				next.ActorID = func(context.Context) (int64, error) { return 8, nil }
			}
			files, _, err := next.UploadWithFailures(t.Context(), channel, []string{path}, []string{parent}, false)
			if err != nil || len(files) != 1 || len(fake.SentFiles()) != 4 {
				t.Fatalf("separate upload files = %+v, part sends = %d, error = %v", files, len(fake.SentFiles()), err)
			}
			jobs, err := svc.ListResumableUploads(t.Context(), personalChannelID)
			if err != nil || len(jobs) != 1 || jobs[0] != job {
				t.Fatalf("original job changed: %+v, error = %v", jobs, err)
			}
		})
	}
}

func TestMultipartReselectAfterCompletionCreatesNewUpload(t *testing.T) {
	svc, _, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 1000
	path := writeTempNamedFile(t, "movie.mkv", bigBody(2500))
	for range 2 {
		files, _, err := svc.UploadWithFailures(t.Context(), personalChannelID, []string{path}, []string{""}, false)
		if err != nil || len(files) != 1 {
			t.Fatalf("upload files = %+v, error = %v", files, err)
		}
	}
	if len(fake.SentFiles()) != 6 || len(fake.SentControls()) != 2 {
		t.Fatalf("part sends = %d, manifests = %d, want two complete uploads", len(fake.SentFiles()), len(fake.SentControls()))
	}
}

func TestMultipartReselectPrefersMostConfirmedBytes(t *testing.T) {
	svc, _, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 1000
	path := writeTempNamedFile(t, "movie.mkv", bigBody(2500))
	original := interruptReselectedUpload(t, svc, fake, path, 2)
	// Older versions created another job for every reselect. Hide the first
	// job until both attempts have real, independent part receipts.
	if err := svc.setUploadJobStatus(t.Context(), original.JobID, resumeComplete, ""); err != nil {
		t.Fatal(err)
	}
	interruptReselectedUpload(t, svc, fake, path, 1)
	if err := svc.setUploadJobStatus(t.Context(), original.JobID, original.Status, original.Error); err != nil {
		t.Fatal(err)
	}

	files, _, err := svc.UploadWithFailures(t.Context(), personalChannelID, []string{path}, []string{""}, false)
	if err != nil || len(files) != 1 {
		t.Fatalf("reselect files = %+v, error = %v", files, err)
	}
	sent := fake.SentFiles()
	if len(sent) != 4 {
		t.Fatalf("part sends = %d, want only 1 more after the 3 previous sends", len(sent))
	}
	last, err := projection.Parse(sent[3].Caption)
	if err != nil || last.UploadUUID != original.JobID || last.PartIndex != 2 {
		t.Fatalf("resumed part = %+v, error = %v", last, err)
	}
}

func TestMultipartReselectRetainsReplacementOnHistoryFailure(t *testing.T) {
	svc, _, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 1000
	path := writeTempNamedFile(t, "movie.mkv", bigBody(2500))
	job := interruptReselectedUpload(t, svc, fake, path, 1)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	next := writeTempNamedFile(t, "movie.mkv", bigBody(2500))
	var released string
	ctx := WithPreviousUploadSource(t.Context(), func(source string) { released = source })
	fake.InjectReadFloodWaits(1)
	if _, _, err := svc.UploadWithFailures(ctx, personalChannelID, []string{next}, []string{""}, false); err == nil {
		t.Fatal("history error ignored")
	}
	source, err := svc.UploadJobSource(t.Context(), personalChannelID, job.JobID)
	if err != nil || source != next || released != path {
		t.Fatalf("saved replacement=%t, released original=%t, err=%v", source == next, released == path, err)
	}
	if _, err := svc.ResumeUpload(t.Context(), personalChannelID, job.JobID, ""); err != nil || len(fake.SentFiles()) != 3 {
		t.Fatalf("resume using new source: %v", err)
	}
}

func TestMultipartReselectVerifiesSuspectReceiptAndReportsProgress(t *testing.T) {
	svc, client, job := interruptedHistory(t, changedPartName)
	var progress []float64
	svc.Events = uploadEventFunc(func(event string, args ...any) {
		if event == "upload_progress" {
			progress = append(progress, args[1].(float64))
		}
	})
	path := writeTempNamedFile(t, "movie.mkv", bigBody(6800))
	files, _, err := svc.UploadWithFailures(t.Context(), personalChannelID, []string{path}, []string{""}, false)
	if err != nil || len(files) != 1 || len(client.SentFiles()) != 7 || len(client.reads) != 1 || client.reads[0] != client.target {
		t.Fatalf("job %s: files=%v, sends=%d, reads=%v, err=%v", job.JobID, files, len(client.SentFiles()), client.reads, err)
	}
	if len(progress) < 2 || progress[0] < 88 || progress[0] > 89 || progress[len(progress)-1] != 100 {
		t.Fatalf("expected progress from 6 of 6.8 KB, got %v", progress)
	}
}

func TestMultipartReselectRefusesActiveJob(t *testing.T) {
	svc, _, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 1000
	path := writeTempNamedFile(t, "movie.mkv", bigBody(2500))
	original := interruptReselectedUpload(t, svc, fake, path, 1)
	if err := svc.setUploadJobStatus(t.Context(), original.JobID, resumeUploading, ""); err != nil {
		t.Fatal(err)
	}
	_, failures, err := svc.UploadWithFailures(t.Context(), personalChannelID, []string{path}, []string{""}, false)
	if err == nil || len(failures) != 1 || failures[0].Retryable || failures[0].Code != "resumable_upload" || len(fake.SentFiles()) != 1 {
		t.Fatalf("active job duplicated: failures=%v, sends=%d, err=%v", failures, len(fake.SentFiles()), err)
	}
}
