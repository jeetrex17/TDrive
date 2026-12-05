// Package analytics records bounded, pseudonymous daily installation totals.
package analytics

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Endpoint can be set at build time for releases approved to send analytics.
var Endpoint string

type Feature uint8

const (
	FeatureUpload Feature = 1 << iota
	FeatureDownload
	FeatureGallery
	FeatureStreaming
	FeaturePhotoBackup
	FeatureSharedDrive
	FeatureMount
)

const (
	maxNumber          = math.MaxInt32
	mib                = 1024 * 1024
	maxBytes           = int64(maxNumber) * mib
	dayLayout          = time.DateOnly
	playbackCheckpoint = 20 * time.Second
)

type snapshot struct {
	Version         int     `json:"version"`
	Day             string  `json:"day"`
	Token           string  `json:"token"`
	Sequence        int     `json:"sequence"`
	Active          bool    `json:"active"`
	Setup           bool    `json:"setup"`
	Activated       bool    `json:"activated"`
	Returned        bool    `json:"returned"`
	Uploads         int64   `json:"uploads"`
	UploadedMiB     int64   `json:"uploaded_mib"`
	Downloads       int64   `json:"downloads"`
	DownloadedMiB   int64   `json:"downloaded_mib"`
	StreamedMinutes int64   `json:"streamed_minutes"`
	Features        Feature `json:"features"`
}

// Recorder belongs to the process that owns the local TDrive data directory.
type Recorder struct {
	mu            sync.Mutex
	sendMu        sync.Mutex
	enabled       atomic.Bool
	endpoint      string
	path          string
	client        *http.Client
	state         deviceState
	playbackDirty bool
	lastWrite     time.Time
	now           func() time.Time
	wake          chan struct{}
}

// Open loads installation state. An empty endpoint disables analytics, and
// existingSetup excludes an installation whose first drive predates telemetry.
func Open(dir, endpoint string, existingSetup ...bool) (*Recorder, error) {
	if endpoint == "" {
		return nil, nil
	}
	endpoint, err := validateEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("analytics data directory is missing")
	}
	r := &Recorder{
		endpoint: endpoint,
		path:     filepath.Join(dir, "analytics-v1.json"),
		client:   newHTTPClient(),
		now:      time.Now,
		wake:     make(chan struct{}, 1),
	}
	r.state, err = readState(r.path)
	if err != nil {
		return nil, err
	}
	if len(existingSetup) > 0 && existingSetup[0] {
		r.ObserveExistingSetup()
	}
	return r, nil
}

func validateEndpoint(endpoint string) (string, error) {
	target, err := url.Parse(endpoint)
	if err != nil || target.Hostname() == "" || target.User != nil || target.Fragment != "" ||
		target.RawQuery != "" || target.ForceQuery || target.RawPath != "" {
		return "", errors.New("invalid analytics endpoint")
	}
	host := target.Hostname()
	local := host == "localhost" || net.ParseIP(host).IsLoopback()
	if target.Scheme != "https" && (target.Scheme != "http" || !local) {
		return "", errors.New("analytics endpoint requires HTTPS")
	}
	if target.Path == "" || target.Path == "/" {
		target.Path = "/v1/snapshot"
	}
	if target.Path != "/v1/snapshot" {
		return "", errors.New("invalid analytics endpoint path")
	}
	return target.String(), nil
}

// Enable opens the in-process disclosure gate. It may be called repeatedly.
func (r *Recorder) Enable() {
	if r != nil && r.enabled.CompareAndSwap(false, true) {
		r.signal()
	}
}

// ObserveExistingSetup excludes legacy setups without changing a setup cohort
// already recorded by analytics.
func (r *Recorder) ObserveExistingSetup() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state.SetupSeen {
		return
	}
	next := r.state
	next.SetupSeen = true
	if !r.enabled.Load() {
		r.state = next
		return
	}
	r.store(next)
}

// Active records qualifying interactive use.
func (r *Recorder) Active() {
	r.recordToday(func(day *dailyState, state *deviceState, _ string) {
		markActive(day, state)
	})
}

// Setup records the installation's first successfully connected drive.
func (r *Recorder) Setup() {
	r.recordToday(func(day *dailyState, state *deviceState, _ string) {
		markActive(day, state)
		if !state.SetupSeen {
			state.SetupSeen = true
			day.Report.Setup = true
		}
	})
}

func (r *Recorder) Feature(feature Feature) {
	const allFeatures = FeatureUpload | FeatureDownload | FeatureGallery | FeatureStreaming |
		FeaturePhotoBackup | FeatureSharedDrive | FeatureMount
	if feature == 0 || feature&^allFeatures != 0 {
		return
	}
	r.recordToday(func(day *dailyState, state *deviceState, _ string) {
		day.Report.Features |= feature
		if feature != FeaturePhotoBackup {
			markActive(day, state)
		}
	})
}

func (r *Recorder) Upload(bytes int64) {
	r.RecordUpload(1, bytes, false)
}

func (r *Recorder) Download(bytes int64) {
	r.RecordDownload(1, bytes)
}

func (r *Recorder) RecordUpload(files, bytes int64, backup bool) {
	r.transfer("", files, bytes, true, backup)
}

func (r *Recorder) RecordDownload(files, bytes int64) {
	r.transfer("", files, bytes, false, false)
}

// The Once methods deduplicate completion receipts within the reporting window.
// A keyed digest of operation is stored locally. The operation never leaves the device.
func (r *Recorder) UploadOnce(operation string, bytes int64) {
	r.transfer(operation, 1, bytes, true, false)
}

func (r *Recorder) DownloadOnce(operation string, files, bytes int64) {
	r.transfer(operation, files, bytes, false, false)
}

func (r *Recorder) BackupOnce(operation string, bytes int64) {
	r.transfer(operation, 1, bytes, true, true)
}

func (r *Recorder) transfer(operation string, files, bytes int64, upload, backup bool) {
	if files < 1 || bytes < 0 {
		return
	}
	r.recordToday(func(day *dailyState, state *deviceState, date string) {
		if operation != "" && !state.acceptReceipt(operation, date) {
			return
		}
		if backup {
			day.Report.Features |= FeaturePhotoBackup
		} else {
			markActive(day, state)
			markActivated(day, state)
		}
		if upload {
			day.Report.Uploads = min(maxNumber, day.Report.Uploads+min(files, maxNumber))
			day.UploadedBytes = min(maxBytes, day.UploadedBytes+min(bytes, maxBytes))
			if !backup {
				day.Report.Features |= FeatureUpload
			}
			return
		}
		day.Report.Downloads = min(maxNumber, day.Report.Downloads+min(files, maxNumber))
		day.DownloadedBytes = min(maxBytes, day.DownloadedBytes+min(bytes, maxBytes))
		day.Report.Features |= FeatureDownload
	})
}

// Stream records elapsed, advancing playback ending now.
func (r *Recorder) Stream(duration time.Duration) {
	if r == nil || duration <= 0 {
		return
	}
	end := r.now()
	r.Play(end.Add(-duration), end)
}

// Play records verified advancing playback and splits time at UTC midnight.
func (r *Recorder) Play(from, to time.Time) {
	if r == nil || !r.enabled.Load() || !from.Before(to) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now().UTC()
	earliest := dayStart(now).AddDate(0, 0, -2)
	to = to.UTC()
	if !to.After(earliest) || to.After(now.Add(time.Second)) {
		return
	}
	next := r.state.clone(now)
	from = from.UTC()
	if from.Before(earliest) {
		from = earliest
	}
	changed := false
	for cursor := from; cursor.Before(to); {
		end := dayStart(cursor).AddDate(0, 0, 1)
		if to.Before(end) {
			end = to
		}
		changed = recordPlayback(&next, cursor, end) || changed
		cursor = end
	}
	if !changed {
		return
	}
	r.state = next
	r.playbackDirty = true
	// Playback callbacks can arrive every second. Reserve persists before
	// sending, and these checkpoints limit playback lost on an abrupt exit.
	if now.Sub(r.lastWrite) >= playbackCheckpoint && r.store(next) {
		r.signal()
	}
}

func recordPlayback(state *deviceState, from, end time.Time) bool {
	return state.record(from.Format(dayLayout), func(day *dailyState, state *deviceState, _ string) {
		if day.PlaybackThrough.After(from) {
			from = day.PlaybackThrough
		}
		if !from.Before(end) {
			return
		}
		day.Playback += end.Sub(from)
		day.PlaybackThrough = end
		day.Report.Features |= FeatureStreaming
		markActive(day, state)
		if day.Playback >= time.Minute {
			markActivated(day, state)
		}
	})
}

func markActive(day *dailyState, state *deviceState) {
	day.Report.Active = true
	if state.ActivationAck && cohortReturnDay(state.ActivationDay) == day.Report.Day {
		day.Report.Returned = true
	}
}

func markActivated(day *dailyState, state *deviceState) {
	if day.Report.Setup && !day.Report.Activated {
		day.Report.Activated = true
		state.ActivationDay = day.Report.Day
	}
}

func (r *Recorder) recordToday(apply func(*dailyState, *deviceState, string)) {
	if r == nil || !r.enabled.Load() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now().UTC()
	next := r.state.clone(now)
	if next.record(now.Format(dayLayout), apply) && r.store(next) {
		r.signal()
	}
}

func digest(secret []byte, purpose, value string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(purpose))
	mac.Write([]byte{0})
	mac.Write([]byte(value))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

func newState() deviceState {
	secret := make([]byte, 32)
	rand.Read(secret)
	return deviceState{Secret: secret}
}

func dayStart(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func cohortReturnDay(day string) string {
	parsed, err := time.Parse(dayLayout, day)
	if err != nil {
		return ""
	}
	return parsed.AddDate(0, 0, 7).Format(dayLayout)
}
