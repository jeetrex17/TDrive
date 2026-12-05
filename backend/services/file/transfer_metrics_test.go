package file

import (
	"bytes"
	"path/filepath"
	"slices"
	"testing"

	"TDrive/backend/projection"
)

type transferMetric struct {
	files, bytes int64
	backup       bool
}

type transferMetricRecorder struct {
	uploads, downloads []transferMetric
	uploadJobIDs       []string
	downloadJobIDs     []string
}

func (r *transferMetricRecorder) Active() {}

func (r *transferMetricRecorder) RecordUpload(files, bytes int64, backup bool) {
	r.uploads = append(r.uploads, transferMetric{files: files, bytes: bytes, backup: backup})
}

func (r *transferMetricRecorder) UploadOnce(operation string, bytes int64) {
	r.uploadJobIDs = append(r.uploadJobIDs, operation)
	r.RecordUpload(1, bytes, false)
}

func (r *transferMetricRecorder) RecordDownload(files, bytes int64) {
	r.downloads = append(r.downloads, transferMetric{files: files, bytes: bytes})
}

func (r *transferMetricRecorder) DownloadOnce(operation string, files, bytes int64) {
	r.downloadJobIDs = append(r.downloadJobIDs, operation)
	r.RecordDownload(files, bytes)
}

func TestTransferMetricsWaitForResumableUploadCommit(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	metrics := &transferMetricRecorder{}
	svc.TransferMetrics = metrics
	svc.MaxUploadBytes = 1000
	const size = 3503
	path := writeTempNamedFile(t, "resumable.bin", bigBody(size))
	svc.afterVisiblePartSend = func(index int, _ int64) {
		if index == 0 {
			panic("simulated part receipt interruption")
		}
	}
	if _, err := svc.Upload(t.Context(), personalChannelID, []string{path}, []string{""}, false); err == nil {
		t.Fatal("interrupted upload succeeded")
	}
	if len(metrics.uploads) != 0 {
		t.Fatalf("partial upload counted: %v", metrics.uploads)
	}
	restarted := restartedUploadService(svc)
	restarted.TransferMetrics = metrics
	jobs, err := restarted.ListResumableUploads(t.Context(), personalChannelID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("upload jobs = %+v, err %v", jobs, err)
	}
	jobID := jobs[0].JobID
	if _, err := restarted.ResumeUpload(t.Context(), personalChannelID, jobID, ""); err != nil {
		t.Fatalf("resume upload: %v", err)
	}
	if _, err := restarted.ResumeUpload(t.Context(), personalChannelID, jobID, ""); err == nil {
		t.Fatal("completed job resumed again")
	}
	if !slices.Equal(metrics.uploads, []transferMetric{{files: 1, bytes: size}}) || !slices.Equal(metrics.uploadJobIDs, []string{jobID}) {
		t.Fatalf("resumable upload metrics = %v, IDs = %v", metrics.uploads, metrics.uploadJobIDs)
	}
}

func TestTransferMetricsCountResumableDownloadPublicationOnce(t *testing.T) {
	svc, _, jobID, _, data := pausedDownloadFixture(t)
	metrics := &transferMetricRecorder{}
	svc.TransferMetrics = metrics
	for range 2 {
		if result := svc.ResumeDownload(t.Context(), jobID); result.Status != "success" {
			t.Fatalf("resume download = %+v", result)
		}
	}
	if !slices.Equal(metrics.downloads, []transferMetric{{files: 1, bytes: int64(len(data))}}) || !slices.Equal(metrics.downloadJobIDs, []string{jobID}) {
		t.Fatalf("resumable download metrics = %v, IDs = %v", metrics.downloads, metrics.downloadJobIDs)
	}
}

func TestTransferMetricsReportLogicalBytesForCompletedTransfers(t *testing.T) {
	svc, db, tg, _ := newTestService(t)
	metrics := &transferMetricRecorder{}
	svc.TransferMetrics = metrics
	svc.MaxUploadBytes = 1000
	svc.FloodWaitRetry = instantRetryPolicy()
	configureEncryptedUpload(t, svc, bytes.Repeat([]byte{0x4a}, 32))
	project(t, db, personalChannelID, 10, 7, projection.Op{
		Type: projection.OpMkdir, Obj: "d:metrics", Parent: projection.RootParent, Name: "Metrics",
	})

	for _, test := range []struct {
		name string
		size int
	}{
		{"first.bin", 512}, {"multipart.bin", 3503},
	} {
		tg.InjectTransientFailures(2)
		path := writeTempNamedFile(t, test.name, bigBody(test.size))
		if _, err := svc.Upload(t.Context(), personalChannelID, []string{path}, []string{"d:metrics"}, true); err != nil {
			t.Fatalf("upload: %v", err)
		}
	}
	if _, err := svc.Upload(t.Context(), personalChannelID, []string{filepath.Join(t.TempDir(), "missing.bin")}, []string{"d:metrics"}, false); err == nil {
		t.Fatal("missing file upload succeeded")
	}
	backup := writeTempNamedFile(t, "backup.mkv", bigBody(1234))
	if _, err := svc.UploadBackup(t.Context(), personalChannelID, backup, "d:metrics", true); err != nil {
		t.Fatalf("backup upload: %v", err)
	}
	wantUploads := []transferMetric{{files: 1, bytes: 512}, {files: 1, bytes: 3503}, {files: 1, bytes: 1234, backup: true}}
	if !slices.Equal(metrics.uploads, wantUploads) {
		t.Fatalf("upload metrics = %v, want %v", metrics.uploads, wantUploads)
	}

	if got := svc.DownloadFolder(t.Context(), personalChannelID, "d:metrics", func(string) (string, error) { return "", nil }); got.Status != "canceled" {
		t.Fatalf("canceled folder download = %+v", got)
	}
	dest := t.TempDir()
	if got := svc.DownloadFolder(t.Context(), personalChannelID, "d:metrics", func(string) (string, error) { return dest, nil }); got.Status != "success" {
		t.Fatalf("folder download = %+v", got)
	}
	wantDownloads := []transferMetric{{files: 3, bytes: 512 + 3503 + 1234}}
	if !slices.Equal(metrics.downloads, wantDownloads) {
		t.Fatalf("download metrics = %v, want %v", metrics.downloads, wantDownloads)
	}
}
