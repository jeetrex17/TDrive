package file

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

// interruptedMultipartUpload leaves a three-part upload whose first part was
// sent but not recorded, as after a crash, and returns its job.
func interruptedMultipartUpload(t *testing.T, name string) (*Service, *tgclient.Fake, uploadJob, []byte) {
	t.Helper()
	svc, _, fakeTG, _ := newTestService(t)
	svc.MaxUploadBytes = 1000
	body := bigBody(2500)
	path := writeTempNamedFile(t, name, body)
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
	return restarted, fakeTG, job, body
}

// sendPartAs puts part 1 in Telegram the way an earlier attempt could have,
// under the given attachment name and with its planned size changed by delta.
func sendPartAs(t *testing.T, fakeTG *tgclient.Fake, job uploadJob, body []byte, name string, delta int64) {
	t.Helper()
	plan := uploadPartPlan{partSize: job.PartSize, partCount: job.PartCount}
	offset, size, err := plan.window(job.Size, 1)
	if err != nil {
		t.Fatal(err)
	}
	op := projection.Op{Type: projection.OpFilePart, UploadUUID: job.ID, PartIndex: 1, FileSize: size}
	randomID, err := tgclient.StableRandomID(job.ID, fmt.Sprintf("part:%d", 1))
	if err != nil {
		t.Fatal(err)
	}
	length := size + delta
	peer := tgclient.InputPeer{ChannelID: personalChannelID, AccessHash: 99}
	if _, err := fakeTG.SendFileWithRandomID(t.Context(), peer, bytes.NewReader(body[offset:offset+length]),
		name, projection.Format(op), length, nil, randomID); err != nil {
		t.Fatal(err)
	}
}

// Telegram rewrites long attachment names (spaces and dashes become
// underscores). The name is cosmetic, so such parts must still resume.
func TestResumeAcceptsPartsTelegramRenamed(t *testing.T) {
	const name = "Some Long Show Name - 01 (1080p) [Release Group] - extra words.bin"
	svc, fakeTG, job, body := interruptedMultipartUpload(t, name)
	renamed := strings.NewReplacer(" ", "_", "-", "_").Replace(partAttachmentName(job.Name, 1, job.PartCount))
	sendPartAs(t, fakeTG, job, body, renamed, 0)

	meta, err := svc.ResumeUpload(t.Context(), personalChannelID, job.ID, "")
	if err != nil {
		t.Fatalf("resume with a renamed part: %v", err)
	}
	if meta.Size != int64(len(body)) {
		t.Fatalf("resumed size = %d, want %d", meta.Size, len(body))
	}
	if got := len(fakeTG.SentControls()); got != 1 {
		t.Fatalf("manifest sends = %d, want 1", got)
	}
}

// A part whose size differs cannot be used. The upload asks for a restart, and
// discarding still removes every part and the job instead of failing with the
// same mismatch and staying stuck in Activity.
func TestDiscardRemovesUploadWhosePartHasWrongSize(t *testing.T) {
	svc, fakeTG, job, body := interruptedMultipartUpload(t, "movie.bin")
	sendPartAs(t, fakeTG, job, body, partAttachmentName(job.Name, 1, job.PartCount), -1)

	if _, err := svc.ResumeUpload(t.Context(), personalChannelID, job.ID, ""); err == nil || !strings.Contains(err.Error(), "does not match job") {
		t.Fatalf("resume with a wrong-size part: %v", err)
	}
	if jobs, err := svc.ListResumableUploads(t.Context(), personalChannelID); err != nil || len(jobs) != 1 || jobs[0].Status != resumeRestartRequired {
		t.Fatalf("job after wrong-size part = %+v, err %v, want %s", jobs, err, resumeRestartRequired)
	}
	if err := svc.CancelResumableUpload(t.Context(), personalChannelID, job.ID); err != nil {
		t.Fatalf("discard with a wrong-size part: %v", err)
	}
	if jobs, err := svc.ListResumableUploads(t.Context(), personalChannelID); err != nil || len(jobs) != 0 {
		t.Fatalf("jobs after discard = %+v, err %v", jobs, err)
	}
	history, err := fakeTG.GetHistory(t.Context(), tgclient.InputPeer{ChannelID: personalChannelID, AccessHash: 99}, 0, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range history {
		if parsed, err := projection.Parse(msg.Text); err == nil && parsed.UploadUUID == job.ID {
			t.Fatalf("discard left upload message %d in Telegram", msg.MsgID)
		}
	}
}
