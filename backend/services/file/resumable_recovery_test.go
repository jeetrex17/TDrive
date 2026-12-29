package file

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

// Vary Telegram's history independently of the accepted document bytes.
type uploadHistoryOverride struct {
	*tgclient.Fake
	target int64
	change func(tgclient.HistoryMessage) tgclient.HistoryMessage
	reads  []int64
}

func (c *uploadHistoryOverride) GetHistory(ctx context.Context, peer tgclient.InputPeer, minID, offset int64, limit int) ([]tgclient.HistoryMessage, error) {
	page, err := c.Fake.GetHistory(ctx, peer, minID, offset, limit)
	for i, msg := range page {
		if msg.MsgID == c.target {
			page[i] = c.change(msg)
		}
	}
	return page, err
}

func (c *uploadHistoryOverride) DownloadFile(ctx context.Context, peer tgclient.InputPeer, id int64, w io.Writer, progress func(int64, int64)) error {
	c.reads = append(c.reads, id)
	return c.Fake.DownloadFile(ctx, peer, id, w, progress)
}

func interruptedHistory(t *testing.T, change func(tgclient.HistoryMessage) tgclient.HistoryMessage) (*Service, *uploadHistoryOverride, ResumableUpload) {
	t.Helper()
	svc, _, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 1000
	path := writeTempNamedFile(t, "movie.mkv", bigBody(6800))
	job := interruptReselectedUpload(t, svc, fake, path, 6)
	client := &uploadHistoryOverride{Fake: fake, target: fake.SentFiles()[5].MsgID, change: change}
	restarted := restartedUploadService(svc)
	restarted.TG = client
	return restarted, client, job
}

func changedPartName(msg tgclient.HistoryMessage) tgclient.HistoryMessage {
	msg.DocumentName = "renamed.part5"
	return msg
}

func wrongPartCaption(msg tgclient.HistoryMessage) tgclient.HistoryMessage {
	op, _ := projection.Parse(msg.Text)
	op.FileSize++
	msg.Text = projection.Format(op)
	return msg
}

func TestMultipartRecoveryVerifiesOnlySuspectPart(t *testing.T) {
	for label, change := range map[string]func(tgclient.HistoryMessage) tgclient.HistoryMessage{
		"name":          changedPartName,
		"missing name":  func(m tgclient.HistoryMessage) tgclient.HistoryMessage { m.DocumentName = ""; return m },
		"size":          func(m tgclient.HistoryMessage) tgclient.HistoryMessage { m.MediaSize++; return m },
		"stale caption": wrongPartCaption,
	} {
		t.Run(label, func(t *testing.T) {
			svc, client, job := interruptedHistory(t, change)
			meta, err := svc.ResumeUpload(t.Context(), personalChannelID, job.JobID, "")
			if err != nil || meta.MsgID == 0 || len(client.SentFiles()) != 7 {
				t.Fatalf("resume: metadata=%+v, sends=%d, err=%v", meta, len(client.SentFiles()), err)
			}
			if !slices.Equal(client.reads, []int64{client.target}) {
				t.Fatalf("verification reads=%v, want only suspect part %d", client.reads, client.target)
			}
			parts, err := projection.MultipartParts(svc.DB, personalChannelID, int64(meta.MsgID))
			if err != nil || len(parts) != 7 || parts[5].MsgID != client.target {
				t.Fatalf("published parts=%v, err=%v", parts, err)
			}
		})
	}
}

func TestMultipartRecoveryDiscardRecordedMismatch(t *testing.T) {
	for label, change := range map[string]func(tgclient.HistoryMessage) tgclient.HistoryMessage{
		"name":    changedPartName,
		"caption": wrongPartCaption,
		"size":    func(m tgclient.HistoryMessage) tgclient.HistoryMessage { m.MediaSize = 0; return m },
	} {
		t.Run(label, func(t *testing.T) {
			svc, client, job := interruptedHistory(t, change)
			if err := svc.CancelResumableUpload(t.Context(), personalChannelID, job.JobID); err != nil {
				t.Fatal(err)
			}
			deleted := client.DeletedBatches()
			if len(deleted) != 1 || len(deleted[0]) != 6 || len(client.reads) != 0 {
				t.Fatalf("discard: deletes=%v, unnecessary reads=%v", deleted, client.reads)
			}
			for _, file := range client.SentFiles() {
				if !slices.Contains(deleted[0], file.MsgID) {
					t.Fatalf("missed part %d", file.MsgID)
				}
			}
			jobs, err := svc.ListResumableUploads(t.Context(), personalChannelID)
			if err != nil || len(jobs) != 0 {
				t.Fatalf("jobs=%v, err=%v", jobs, err)
			}
		})
	}
}

func TestMultipartRecoveryCorruptBytesRequireDiscard(t *testing.T) {
	for label, body := range map[string][]byte{"different": make([]byte, 1000), "short": bigBody(999), "long": bigBody(1001)} {
		t.Run(label, func(t *testing.T) {
			svc, client, job := interruptedHistory(t, changedPartName)
			client.SeedDocumentBody(client.target, body)
			_, err := svc.ResumeUpload(t.Context(), personalChannelID, job.JobID, "")
			if !errors.Is(err, errResumablePartMismatch) || len(client.SentControls()) != 0 || len(client.SentFiles()) != 6 {
				t.Fatalf("corrupt part: err=%v, sent %d files, %d manifests", err, len(client.SentFiles()), len(client.SentControls()))
			}
			jobs, err := svc.ListResumableUploads(t.Context(), personalChannelID)
			if err != nil || len(jobs) != 1 || jobs[0].Status != resumeRestartRequired {
				t.Fatalf("jobs=%v, err=%v", jobs, err)
			}
			if err := svc.CancelResumableUpload(t.Context(), personalChannelID, job.JobID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMultipartRecoveryRefusesWrongOwnerOrReceipt(t *testing.T) {
	for label, change := range map[string]func(tgclient.HistoryMessage) tgclient.HistoryMessage{
		"sender":  func(m tgclient.HistoryMessage) tgclient.HistoryMessage { m.FromID++; return m },
		"message": func(m tgclient.HistoryMessage) tgclient.HistoryMessage { m.MsgID += 100; return m },
		"caption": func(m tgclient.HistoryMessage) tgclient.HistoryMessage { m.Text = "unrelated"; return m },
	} {
		t.Run(label, func(t *testing.T) {
			svc, client, job := interruptedHistory(t, change)
			if _, err := svc.ResumeUpload(t.Context(), personalChannelID, job.JobID, ""); err == nil {
				t.Fatal("invalid part accepted")
			}
			if err := svc.CancelResumableUpload(t.Context(), personalChannelID, job.JobID); err == nil {
				t.Fatal("invalid part discarded")
			}
			if len(client.DeletedBatches()) != 0 || len(client.SentControls()) != 0 || len(client.SentFiles()) != 6 {
				t.Fatal("unexpected delete or publication")
			}
		})
	}
}

func TestMultipartRecoveryProtectsPublishedFileWhenPartIsSuspect(t *testing.T) {
	svc, client, job := interruptedHistory(t, changedPartName)
	saved, err := svc.loadUploadJob(t.Context(), job.JobID)
	if err != nil {
		t.Fatal(err)
	}
	peer := tgclient.InputPeer{ChannelID: personalChannelID, AccessHash: 99}
	if _, err := client.SendControl(t.Context(), peer, projection.Format(uploadJobManifest(saved)), true); err != nil {
		t.Fatal(err)
	}
	client.SeedDocumentBody(client.target, make([]byte, 1000))
	if _, err := svc.ResumeUpload(t.Context(), personalChannelID, job.JobID, ""); err == nil {
		t.Fatal("published file with unverified parts reported success")
	}
	jobs, err := svc.ListResumableUploads(t.Context(), personalChannelID)
	if err != nil || len(jobs) != 1 || jobs[0].Status != resumeManifestUncertain {
		t.Fatalf("lost publication protection: jobs=%v, err=%v", jobs, err)
	}
	if err := svc.CancelResumableUpload(t.Context(), personalChannelID, job.JobID); err == nil {
		t.Fatal("discarded a published file")
	}
	_, _, err = svc.UploadWithFailures(t.Context(), personalChannelID, []string{saved.Path}, []string{""}, false)
	if err == nil || len(client.SentControls()) != 1 || len(client.DeletedBatches()) != 0 || len(client.SentFiles()) != 6 {
		t.Fatalf("pending commit duplicated or deleted, error=%v", err)
	}
}

func TestMultipartRecoveryDiscardAfterSyncWithInvalidPartSize(t *testing.T) {
	svc, db, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 1000
	path := writeTempNamedFile(t, "oversize.bin", bigBody(2500))
	// Sync observed an incorrect part length before the sender saved a receipt.
	svc.afterVisiblePartSend = func(_ int, _ int64) { panic("lost receipt") }
	if _, err := svc.Upload(t.Context(), personalChannelID, []string{path}, []string{""}, false); err == nil {
		t.Fatal("expected interruption")
	}
	sent := fake.SentFiles()[0]
	msg := wrongPartCaption(tgclient.HistoryMessage{Text: sent.Caption})
	op, err := projection.Parse(msg.Text)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := projection.ProjectFromOp(db, personalChannelID, sent.MsgID, op, 7, msg.Text); err != nil {
		t.Fatal(err)
	}
	restarted := restartedUploadService(svc)
	restarted.TG = &uploadHistoryOverride{Fake: fake, target: sent.MsgID, change: wrongPartCaption}
	if _, err := restarted.ResumeUpload(t.Context(), personalChannelID, op.UploadUUID, ""); err == nil {
		t.Fatal("inconsistent receipt was published")
	}
	if err := restarted.CancelResumableUpload(t.Context(), personalChannelID, op.UploadUUID); err != nil {
		t.Fatal(err)
	}
	deleted := fake.DeletedBatches()
	if len(deleted) != 1 || !slices.Equal(deleted[0], []int64{sent.MsgID}) {
		t.Fatalf("unexpected deletes %v", deleted)
	}
}

func TestMultipartRecoveryRetriesDiscardWithoutResending(t *testing.T) {
	svc, client, job := interruptedHistory(t, changedPartName)
	failure := errors.New("deletion interrupted")
	svc.TG = &failingSweepClient{Fake: client.Fake, failID: client.target, err: failure}
	if err := svc.CancelResumableUpload(t.Context(), personalChannelID, job.JobID); !errors.Is(err, failure) {
		t.Fatalf("unexpected cancel result: %v", err)
	}
	svc = restartedUploadService(svc)
	svc.TG = client
	jobs, err := svc.ListResumableUploads(t.Context(), personalChannelID)
	if err != nil || len(jobs) != 1 || jobs[0].Status != resumeCanceling {
		t.Fatalf("jobs=%v, err=%v", jobs, err)
	}
	if _, err := svc.ResumeUpload(t.Context(), personalChannelID, job.JobID, ""); err == nil {
		t.Fatal("resumed a partially discarded job")
	}
	if err := svc.CancelResumableUpload(t.Context(), personalChannelID, job.JobID); err != nil {
		t.Fatal(err)
	}
	queued, err := projection.PendingPartCleanup(svc.DB, personalChannelID)
	if err != nil || len(queued) != 0 || len(client.SentFiles()) != 6 || len(client.DeletedBatches()) != 1 {
		t.Fatalf("queue=%v, sends=%d, deleted=%v, err=%v", queued, len(client.SentFiles()), client.DeletedBatches(), err)
	}
}

type changedCaptionClient struct{ *uploadHistoryOverride }

func (c changedCaptionClient) GetChannelMessage(ctx context.Context, peer tgclient.InputPeer, id int64) (tgclient.HistoryMessage, error) {
	msg, err := c.Fake.GetChannelMessage(ctx, peer, id)
	if id == c.target {
		return c.change(msg), err
	}
	return msg, err
}

func TestMultipartRecoveryRejectsPersistentInvalidCaption(t *testing.T) {
	svc, client, job := interruptedHistory(t, wrongPartCaption)
	svc.TG = changedCaptionClient{client}
	if _, err := svc.ResumeUpload(t.Context(), personalChannelID, job.JobID, ""); !errors.Is(err, errResumablePartMismatch) {
		t.Fatalf("mismatched caption result: %v", err)
	}
	if len(client.SentControls()) != 0 || len(client.SentFiles()) != 6 {
		t.Fatal("published parts another device could not reconstruct")
	}
	if err := svc.CancelResumableUpload(t.Context(), personalChannelID, job.JobID); err != nil {
		t.Fatal(err)
	}
}

func TestMultipartRecoveryDiscardUnrecordedPartWithBadCaption(t *testing.T) {
	svc, _, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 1000
	path := writeTempNamedFile(t, "movie.mkv", bigBody(2500))
	svc.afterVisiblePartSend = func(_ int, _ int64) { panic("lost receipt") }
	if _, err := svc.Upload(t.Context(), personalChannelID, []string{path}, []string{""}, false); err == nil {
		t.Fatal("expected interruption")
	}
	restarted := restartedUploadService(svc)
	sent := fake.SentFiles()[0]
	client := &uploadHistoryOverride{Fake: fake, target: sent.MsgID, change: wrongPartCaption}
	restarted.TG = changedCaptionClient{client}
	jobs, err := restarted.ListResumableUploads(t.Context(), personalChannelID)
	if err != nil || len(jobs) != 1 || jobs[0].ConfirmedBytes != 0 {
		t.Fatalf("jobs=%v, err=%v", jobs, err)
	}
	if err := restarted.CancelResumableUpload(t.Context(), personalChannelID, jobs[0].JobID); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(client.reads, []int64{sent.MsgID}) || len(fake.DeletedBatches()) != 1 {
		t.Fatalf("verified=%v, deleted=%v", client.reads, fake.DeletedBatches())
	}
}

func TestMultipartRecoveryDiscardRequiresProofAcrossGap(t *testing.T) {
	svc, _, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 1000
	path := writeTempNamedFile(t, "movie.mkv", bigBody(2500))
	job := interruptReselectedUpload(t, svc, fake, path, 1)
	if err := svc.setUploadJobStatus(t.Context(), job.JobID, resumeRestartRequired, ""); err != nil {
		t.Fatal(err)
	}
	// An invalidated send could account for part 1. It cannot account for
	// an unexpected part 2 with different bytes and no receipt.
	op := projection.Op{Type: projection.OpFilePart, UploadUUID: job.JobID, PartIndex: 2, FileSize: 500}
	fake.SeedHistory(tgclient.HistoryMessage{
		MsgID: 200, ChannelID: personalChannelID, FromID: 7, HasMedia: true,
		Text: projection.Format(op), MediaSize: 500, DocumentName: "movie.mkv.part2",
	})
	fake.SeedDocumentBody(200, make([]byte, 500))
	err := svc.CancelResumableUpload(t.Context(), personalChannelID, job.JobID)
	if err == nil || len(fake.DeletedBatches()) != 0 {
		t.Fatalf("discard trusted an unexpected body: deleted=%v, err=%v", fake.DeletedBatches(), err)
	}
}

func TestMultipartRecoveryFailedDiscardCannotExpandTrustOnRetry(t *testing.T) {
	svc, _, fake, _ := newTestService(t)
	svc.MaxUploadBytes = 1000
	body := bigBody(2500)
	path := writeTempNamedFile(t, "movie.mkv", body)
	job := interruptReselectedUpload(t, svc, fake, path, 1)
	if err := svc.setUploadJobStatus(t.Context(), job.JobID, resumeRestartRequired, ""); err != nil {
		t.Fatal(err)
	}
	for i, data := range [][]byte{body[1000:2000], make([]byte, 500)} {
		id := int64(200 + i)
		size := int64(len(data))
		op := projection.Op{Type: projection.OpFilePart, UploadUUID: job.JobID, PartIndex: i + 1, FileSize: size}
		fake.SeedHistory(tgclient.HistoryMessage{
			MsgID: id, ChannelID: personalChannelID, FromID: 7, HasMedia: true,
			Text: projection.Format(op), MediaSize: size, DocumentName: partAttachmentName(job.Name, i+1, 3),
		})
		fake.SeedDocumentBody(id, data)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		err := svc.CancelResumableUpload(t.Context(), personalChannelID, job.JobID)
		if !errors.Is(err, errResumablePartMismatch) || len(fake.DeletedBatches()) != 0 {
			t.Fatalf("attempt %d: deleted=%v, err=%v", attempt, fake.DeletedBatches(), err)
		}
	}
}
