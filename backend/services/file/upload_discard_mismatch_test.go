package file

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

// A part Telegram reports with another attachment name stops the upload from
// resuming. Discard must still remove every part and the job, instead of
// failing with the same mismatch and leaving the upload stuck in Activity.
func TestDiscardRemovesUploadWhosePartNoLongerMatches(t *testing.T) {
	svc, _, fakeTG, _ := newTestService(t)
	svc.MaxUploadBytes = 1000
	body := bigBody(2500)
	path := writeTempNamedFile(t, "movie.bin", body)
	svc.afterVisiblePartSend = func(index int, _ int64) {
		if index == 0 {
			panic("simulated crash")
		}
	}
	_, _ = svc.Upload(t.Context(), personalChannelID, []string{path}, []string{""}, false)
	restarted := restartedUploadService(svc)
	jobs, err := restarted.ListResumableUploads(t.Context(), personalChannelID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs = %+v, err %v", jobs, err)
	}
	job, err := restarted.loadUploadJob(t.Context(), jobs[0].JobID)
	if err != nil {
		t.Fatal(err)
	}
	peer := tgclient.InputPeer{ChannelID: personalChannelID, AccessHash: 99}
	plan := uploadPartPlan{partSize: job.PartSize, partCount: job.PartCount}
	offset, length, err := plan.window(job.Size, 1)
	if err != nil {
		t.Fatal(err)
	}
	op := projection.Op{Type: projection.OpFilePart, UploadUUID: job.ID, PartIndex: 1, FileSize: length}
	randomID, err := tgclient.StableRandomID(job.ID, fmt.Sprintf("part:%d", 1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fakeTG.SendFileWithRandomID(t.Context(), peer, bytes.NewReader(body[offset:offset+length]),
		"renamed by Telegram.bin", projection.Format(op), length, nil, randomID); err != nil {
		t.Fatal(err)
	}

	if _, err := restarted.ResumeUpload(t.Context(), personalChannelID, job.ID, ""); err == nil || !strings.Contains(err.Error(), "does not match job") {
		t.Fatalf("resume with a mismatched part: %v", err)
	}
	if jobs, err := restarted.ListResumableUploads(t.Context(), personalChannelID); err != nil || len(jobs) != 1 || jobs[0].Status != resumeRestartRequired {
		t.Fatalf("job after mismatched part = %+v, err %v, want %s", jobs, err, resumeRestartRequired)
	}
	if err := restarted.CancelResumableUpload(t.Context(), personalChannelID, job.ID); err != nil {
		t.Fatalf("discard with a mismatched part: %v", err)
	}
	if jobs, err := restarted.ListResumableUploads(t.Context(), personalChannelID); err != nil || len(jobs) != 0 {
		t.Fatalf("jobs after discard = %+v, err %v", jobs, err)
	}
	history, err := fakeTG.GetHistory(t.Context(), peer, 0, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range history {
		if parsed, err := projection.Parse(msg.Text); err == nil && parsed.UploadUUID == job.ID {
			t.Fatalf("discard left upload message %d in Telegram", msg.MsgID)
		}
	}
}
