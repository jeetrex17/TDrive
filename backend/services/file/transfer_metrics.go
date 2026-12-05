package file

// TransferMetrics observes user-visible transfers after their logical commit.
// Durable methods accept only a random, local journal job ID for deduplication.
// The metrics implementation must never transmit those operation keys.
type TransferMetrics interface {
	Active()
	RecordUpload(files, bytes int64, backup bool)
	RecordDownload(files, bytes int64)
	UploadOnce(operation string, bytes int64)
	DownloadOnce(operation string, files, bytes int64)
}

func (s *Service) recordTransferActivity() {
	if s.TransferMetrics != nil {
		s.TransferMetrics.Active()
	}
}

func (s *Service) recordUploaded(meta Metadata) {
	if s.TransferMetrics == nil || meta.MsgID <= 0 || meta.PlaintextSize < 0 {
		return
	}
	if meta.resumableJobID != "" {
		s.TransferMetrics.UploadOnce(meta.resumableJobID, meta.PlaintextSize)
		return
	}
	s.TransferMetrics.RecordUpload(1, meta.PlaintextSize, false)
}
