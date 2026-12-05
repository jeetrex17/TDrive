package analytics

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"time"
)

const (
	maxStateSize = 2 * 1024 * 1024
	maxReceipts  = 10_000
)

type dailyState struct {
	Report          snapshot
	UploadedBytes   int64         `json:",omitzero"`
	DownloadedBytes int64         `json:",omitzero"`
	Playback        time.Duration `json:",omitzero"`
	PlaybackThrough time.Time     `json:",omitzero"`
	LastAttempt     time.Time     `json:",omitzero"`
	Acknowledged    int           `json:",omitzero"`
}

type deviceState struct {
	Secret        []byte
	Days          map[string]dailyState `json:",omitempty"`
	Receipts      map[string]string     `json:",omitempty"`
	Attempts      map[string]int        `json:",omitempty"`
	SetupSeen     bool                  `json:",omitzero"`
	ActivationDay string                `json:",omitempty"`
	ActivationAck bool                  `json:",omitzero"`
}

func readState(path string) (deviceState, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return newState(), nil
	}
	if err != nil {
		return deviceState{}, fmt.Errorf("open local analytics state: %w", err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil || info.Size() > maxStateSize {
		return deviceState{}, errors.New("invalid local analytics state size")
	}
	decoder := json.NewDecoder(io.LimitReader(file, maxStateSize))
	var state deviceState
	if err := decoder.Decode(&state); err != nil || len(state.Secret) != 32 {
		return deviceState{}, errors.New("invalid local analytics state")
	}
	return state, nil
}

func (s deviceState) clone(now time.Time) deviceState {
	first := dayStart(now).AddDate(0, 0, -2).Format(dayLayout)
	s.Days = cloneSince(s.Days, first)
	s.Attempts = cloneSince(s.Attempts, first)
	for _, day := range s.Receipts {
		if day < first {
			s.Receipts = maps.Clone(s.Receipts)
			maps.DeleteFunc(s.Receipts, func(_, day string) bool { return day < first })
			break
		}
	}
	if s.ActivationDay != "" && cohortReturnDay(s.ActivationDay) < first {
		s.ActivationDay = ""
		s.ActivationAck = false
	}
	return s
}

func cloneSince[T any](dated map[string]T, first string) map[string]T {
	next := make(map[string]T, len(dated))
	for day, value := range dated {
		if day >= first {
			next[day] = value
		}
	}
	return next
}

func (s *deviceState) acceptReceipt(value, day string) bool {
	key := digest(s.Secret, "local-transfer", value)
	if _, exists := s.Receipts[key]; exists || len(s.Receipts) >= maxReceipts {
		return false
	}
	if s.Receipts == nil {
		s.Receipts = make(map[string]string)
	} else {
		s.Receipts = maps.Clone(s.Receipts)
	}
	s.Receipts[key] = day
	return true
}

func (s *deviceState) record(date string, apply func(*dailyState, *deviceState, string)) bool {
	current := s.Days[date]
	next := current
	next.Report.Day = date
	apply(&next, s, date)
	next.Report.Day = current.Report.Day
	if next == current {
		return false
	}
	next.Report.Day = date
	next.Report.Version = 1
	if next.Report.Token == "" {
		next.Report.Token = digest(s.Secret, "daily-snapshot", date)
	}
	next.Report.Sequence++
	next.Report.UploadedMiB = (next.UploadedBytes + mib/2) / mib
	next.Report.DownloadedMiB = (next.DownloadedBytes + mib/2) / mib
	next.Report.StreamedMinutes = min(1440, int64((next.Playback+time.Minute/2)/time.Minute))
	s.Days[date] = next
	return true
}

func (r *Recorder) store(state deviceState) bool {
	if err := writeState(r.path, state); err != nil {
		slog.Warn("TDrive could not persist usage statistics")
		return false
	}
	r.state = state
	r.playbackDirty = false
	r.lastWrite = r.now()
	return true
}

func writeState(path string, state deviceState) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".analytics-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())

	if err := json.NewEncoder(file).Encode(state); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
