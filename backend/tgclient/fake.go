package tgclient

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

// Fake is an in-memory implementation of Client used by tests. It records
// every send (so tests can assert on TDX1 captions and silent flags), and
// it serves history out of an injectable buffer.
//
// Methods are goroutine-safe.
type Fake struct {
	mu sync.Mutex

	self           int64
	nextMsgID      int64
	nextChannelID  int64
	history        []HistoryMessage // ordered by msg_id ascending
	fileBodies     map[int64][]byte
	sourceBodies   map[sourceBodyKey][]byte
	sentControls   []SentControl
	sentFiles      []SentFile
	deletedBatch   [][]int64
	controlSends   map[sendDedupeKey]int64
	fileSends      map[sendDedupeKey]SendFileResult
	floodWait      int // counter; pre-injects ErrFloodWait this many times before succeeding
	readFloodWait  int // counter; pre-injects ErrFloodWait on GetHistory this many times
	failNextSend   bool
	transientFails int // counter; pre-injects ErrInjectedTransport this many times before succeeding

	channels        map[int64]fakeChannel
	ownedBroadcast  []OwnedBroadcastChannel
	joinedBroadcast []JoinedBroadcastChannel
	forumTopics     map[int64][]ForumTopic
	sourcePeers     []SourcePeer
	publicChannels  map[string]SourcePeer
	channelPhotos   map[int64][]byte // keyed by photo ID
	photoDownloads  int
	dialogWalks     int
	channelLookups  int
	invites         map[string]InviteInfo
	joinRequests    map[int64][]JoinRequest
	requestedJoins  []string
	hiddenRequests  []HiddenJoinRequest
	leftChannels    []InputPeer
	users           map[int64]UserProfile
	selfCalls       int
	resolveCalls    int
	postDenied      map[int64]bool

	pts                  int64 // channel pts counter; incremented on every history-mutating event
	events               []fakeEvent
	tooLongDifference    int // counter; next n GetChannelDifference calls return TooLong
	differenceCalls      int
	missingMessagesCalls int
	fullChannelCalls     int
}

// fakeEvent is one pts-numbered change to channel history: either a new
// message or a batch of deletions. GetChannelDifference replays these.
type fakeEvent struct {
	pts     int64
	msg     *HistoryMessage
	deleted []int64
}

type sourceBodyKey struct {
	kind          PeerKind
	peerID, msgID int64
}

type SentControl struct {
	Peer     InputPeer
	Text     string
	Silent   bool
	MsgID    int64
	RandomID int64
}

type SentFile struct {
	Peer     InputPeer
	Name     string
	Caption  string
	Size     int64
	MsgID    int64
	RandomID int64
}

type sendDedupeKey struct {
	ChannelID int64
	RandomID  int64
}

type HiddenJoinRequest struct {
	Peer     InputPeer
	UserID   int64
	Approved bool
}

type fakeChannel struct {
	Peer  InputPeer
	Title string
	About string
}

var (
	ErrInjectedSend = errors.New("tgclient.Fake: injected send failure")
	// ErrInjectedTransport mimics gotd's wrapped engine-close failure so
	// callers can exercise their transient-retry paths without a real
	// Telegram connection.
	ErrInjectedTransport = errors.New("tgclient.Fake: engine forcibly closed: connection lost")
)

func NewFake(selfID int64) *Fake {
	return &Fake{
		self:           selfID,
		nextMsgID:      100,
		nextChannelID:  10000,
		pts:            1,
		fileBodies:     make(map[int64][]byte),
		sourceBodies:   make(map[sourceBodyKey][]byte),
		forumTopics:    make(map[int64][]ForumTopic),
		publicChannels: make(map[string]SourcePeer),
		controlSends:   make(map[sendDedupeKey]int64),
		fileSends:      make(map[sendDedupeKey]SendFileResult),
		channels:       make(map[int64]fakeChannel),
		invites:        make(map[string]InviteInfo),
		joinRequests:   make(map[int64][]JoinRequest),
		users:          make(map[int64]UserProfile),
	}
}

// recordMessageEvent must be called with f.mu held. It appends msg to
// history, bumps pts, and logs the event so GetChannelDifference can replay
// it later.
func (f *Fake) recordMessageEvent(msg HistoryMessage) {
	f.history = append(f.history, msg)
	f.pts++
	logged := msg
	f.events = append(f.events, fakeEvent{pts: f.pts, msg: &logged})
}

// InjectTransientFailures makes the next n send attempts fail with
// ErrInjectedTransport before succeeding, one failure per attempt.
func (f *Fake) InjectTransientFailures(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transientFails += n
}

func (f *Fake) SetSelfID(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.self = id
}

// Close satisfies Client. The fake holds no connection.
func (f *Fake) Close() {}

// SeedHistory pre-loads messages as if they already existed in the channel.
// Useful for sync tests. Auto-sorts ascending by msg_id.
func (f *Fake) SeedHistory(msgs ...HistoryMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range msgs {
		f.recordMessageEvent(m)
	}
	slices.SortFunc(f.history, func(a, b HistoryMessage) int { return cmp.Compare(a.MsgID, b.MsgID) })
	for _, m := range f.history {
		if m.MsgID >= f.nextMsgID {
			f.nextMsgID = m.MsgID + 1
		}
	}
}

// SeedDocumentBody supplies bytes for a seeded history document without
// invoking the fake's upload mutation path.
func (f *Fake) SeedDocumentBody(msgID int64, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fileBodies[msgID] = bytes.Clone(body)
}

func (f *Fake) SeedSourceDocumentBody(kind PeerKind, peerID, msgID int64, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sourceBodies[sourceBodyKey{kind, peerID, msgID}] = bytes.Clone(body)
}

// InjectFloodWaits causes the next n sends (control or file) to fail with
// ErrFloodWait before succeeding. Drives backoff tests.
func (f *Fake) InjectFloodWaits(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.floodWait = n
}

// InjectReadFloodWaits causes the next n GetHistory calls to fail with
// ErrFloodWait before succeeding. Drives read-side backoff tests.
func (f *Fake) InjectReadFloodWaits(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readFloodWait = n
}

// InjectDifferenceTooLong causes the next n GetChannelDifference calls to
// return TooLong: true, as Telegram does when it refuses to diff and the
// caller must rescan history instead.
func (f *Fake) InjectDifferenceTooLong(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tooLongDifference = n
}

// FailNextSend causes the next send to fail with ErrInjectedSend, then
// resumes normal behavior.
func (f *Fake) FailNextSend() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failNextSend = true
}

func (f *Fake) SentControls() []SentControl {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]SentControl, len(f.sentControls))
	copy(out, f.sentControls)
	return out
}

func (f *Fake) SentFiles() []SentFile {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]SentFile, len(f.sentFiles))
	copy(out, f.sentFiles)
	return out
}

func (f *Fake) DeletedBatches() [][]int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([][]int64, len(f.deletedBatch))
	for i, b := range f.deletedBatch {
		c := make([]int64, len(b))
		copy(c, b)
		out[i] = c
	}
	return out
}

func (f *Fake) RequestedJoins() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.requestedJoins))
	copy(out, f.requestedJoins)
	return out
}

func (f *Fake) HiddenJoinRequests() []HiddenJoinRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]HiddenJoinRequest, len(f.hiddenRequests))
	copy(out, f.hiddenRequests)
	return out
}

func (f *Fake) LeftChannels() []InputPeer {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]InputPeer, len(f.leftChannels))
	copy(out, f.leftChannels)
	return out
}

func (f *Fake) SeedChannel(peer InputPeer, title string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.channels[peer.ChannelID] = fakeChannel{Peer: peer, Title: title}
	if peer.ChannelID >= f.nextChannelID {
		f.nextChannelID = peer.ChannelID + 1
	}
}

// SeedOwnedBroadcastChannels replaces the creator-owned broadcast channels
// returned by discovery. Values are copied so tests cannot alias fake state.
func (f *Fake) SeedOwnedBroadcastChannels(channels ...OwnedBroadcastChannel) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ownedBroadcast = append([]OwnedBroadcastChannel(nil), channels...)
	for _, channel := range channels {
		f.joinedBroadcast = append(f.joinedBroadcast, JoinedBroadcastChannel{ID: channel.ID, AccessHash: channel.AccessHash, Title: channel.Title})
		peer := InputPeer{ChannelID: channel.ID, AccessHash: channel.AccessHash}
		f.channels[channel.ID] = fakeChannel{Peer: peer, Title: channel.Title}
		if channel.ID >= f.nextChannelID {
			f.nextChannelID = channel.ID + 1
		}
	}
}

// SeedChannelPhoto supplies the bytes DownloadChannelPhoto returns for photoID.
func (f *Fake) SeedChannelPhoto(photoID int64, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.channelPhotos == nil {
		f.channelPhotos = make(map[int64][]byte)
	}
	f.channelPhotos[photoID] = bytes.Clone(body)
}

// PhotoDownloads counts DownloadChannelPhoto calls, so tests can tell a
// stored photo from a downloaded one.
func (f *Fake) PhotoDownloads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.photoDownloads
}

func (f *Fake) SeedJoinedBroadcastChannels(channels ...JoinedBroadcastChannel) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.joinedBroadcast = append([]JoinedBroadcastChannel(nil), channels...)
	for _, channel := range channels {
		f.channels[channel.ID] = fakeChannel{Peer: InputPeer{ChannelID: channel.ID, AccessHash: channel.AccessHash}, Title: channel.Title}
	}
}

func (f *Fake) SeedMediaSourcePeers(peers ...SourcePeer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sourcePeers = append([]SourcePeer(nil), peers...)
}

func (f *Fake) SeedPublicChannel(username string, peer SourcePeer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	peer.Kind = PeerChannel
	peer.Username = username
	f.publicChannels[strings.ToLower(username)] = peer
}

func (f *Fake) SeedInvite(hash string, info InviteInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invites[hash] = info
	if info.ChannelID != 0 {
		f.channels[info.ChannelID] = fakeChannel{
			Peer:  InputPeer{ChannelID: info.ChannelID, AccessHash: info.AccessHash},
			Title: info.Title,
		}
		if info.ChannelID >= f.nextChannelID {
			f.nextChannelID = info.ChannelID + 1
		}
	}
}

func (f *Fake) SeedJoinRequests(channelID int64, reqs ...JoinRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]JoinRequest, len(reqs))
	copy(cp, reqs)
	f.joinRequests[channelID] = cp
}

func (f *Fake) SeedUser(user UserProfile) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[user.ID] = user
}

func (f *Fake) SelfProfileCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.selfCalls
}

func (f *Fake) ResolveUsersFromMessagesCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resolveCalls
}

// DifferenceCalls reports how many times GetChannelDifference was called.
func (f *Fake) DifferenceCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.differenceCalls
}

// MissingMessagesCalls reports how many times MissingMessages was called.
// Tests use it to assert the diff-based sync path avoids the older
// existence-probing path.
func (f *Fake) MissingMessagesCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.missingMessagesCalls
}

// FullChannelCalls reports how many times GetChannelPts was called.
func (f *Fake) FullChannelCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fullChannelCalls
}

// EditLastControlText simulates a member editing a TDX1 caption from the
// regular Telegram client. The history record's text changes; msg_id stays
// the same. Returns the msg_id mutated.
func (f *Fake) EditLastControlText(newText string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sentControls) == 0 {
		return 0, fmt.Errorf("tgclient.Fake: no controls to edit")
	}
	last := &f.sentControls[len(f.sentControls)-1]
	last.Text = newText
	for i := range f.history {
		if f.history[i].MsgID == last.MsgID {
			f.history[i].Text = newText
			return last.MsgID, nil
		}
	}
	return 0, fmt.Errorf("tgclient.Fake: msg %d not in history", last.MsgID)
}

func (f *Fake) SelfID(ctx context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.self, nil
}

func (f *Fake) SelfProfile(ctx context.Context) (UserProfile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.selfCalls++
	if user, ok := f.users[f.self]; ok {
		return user, nil
	}
	return UserProfile{ID: f.self, FirstName: "Self"}, nil
}

func (f *Fake) ResolveUsersFromMessages(ctx context.Context, peer InputPeer, refs []UserMessageRef) ([]UserProfile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolveCalls++
	out := make([]UserProfile, 0, len(refs))
	for _, ref := range refs {
		if user, ok := f.users[ref.UserID]; ok {
			out = append(out, user)
		}
	}
	return out, nil
}

func (f *Fake) SendControl(ctx context.Context, peer InputPeer, text string, silent bool) (int64, error) {
	return f.SendControlWithRandomID(ctx, peer, text, silent, randomID())
}

func (f *Fake) SendControlWithRandomID(ctx context.Context, peer InputPeer, text string, silent bool, sendRandomID int64) (int64, error) {
	if sendRandomID <= 0 {
		return 0, fmt.Errorf("tgclient.Fake: random id must be positive")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := sendDedupeKey{ChannelID: peer.ChannelID, RandomID: sendRandomID}
	if msgID, ok := f.controlSends[key]; ok {
		return msgID, nil
	}
	if f.failNextSend {
		f.failNextSend = false
		return 0, ErrInjectedSend
	}
	if f.transientFails > 0 {
		f.transientFails--
		return 0, ErrInjectedTransport
	}
	if f.floodWait > 0 {
		f.floodWait--
		return 0, NewFloodWaitError(10 * time.Millisecond)
	}
	id := f.nextMsgID
	f.nextMsgID++
	f.controlSends[key] = id
	f.sentControls = append(f.sentControls, SentControl{Peer: peer, Text: text, Silent: silent, MsgID: id, RandomID: sendRandomID})
	f.recordMessageEvent(HistoryMessage{
		MsgID:     id,
		Date:      0,
		FromID:    f.self,
		Outgoing:  true,
		Text:      text,
		HasMedia:  false,
		MediaSize: 0,
	})
	return id, nil
}

func (f *Fake) SendFile(ctx context.Context, peer InputPeer, r io.Reader, name, caption string, totalSize int64, onProgress func(sent, total int64)) (SendFileResult, error) {
	return f.SendFileWithRandomID(ctx, peer, r, name, caption, totalSize, onProgress, randomID())
}

func (f *Fake) SendFileWithRandomID(ctx context.Context, peer InputPeer, r io.Reader, name, caption string, totalSize int64, onProgress func(sent, total int64), sendRandomID int64) (SendFileResult, error) {
	if sendRandomID <= 0 {
		return SendFileResult{}, fmt.Errorf("tgclient.Fake: random id must be positive")
	}
	f.mu.Lock()
	key := sendDedupeKey{ChannelID: peer.ChannelID, RandomID: sendRandomID}
	if result, ok := f.fileSends[key]; ok {
		f.mu.Unlock()
		return result, nil
	}
	if f.failNextSend {
		f.failNextSend = false
		f.mu.Unlock()
		return SendFileResult{}, ErrInjectedSend
	}
	if f.transientFails > 0 {
		f.transientFails--
		f.mu.Unlock()
		return SendFileResult{}, ErrInjectedTransport
	}
	if f.floodWait > 0 {
		f.floodWait--
		f.mu.Unlock()
		return SendFileResult{}, NewFloodWaitError(10 * time.Millisecond)
	}
	f.mu.Unlock()

	var body bytes.Buffer
	// Drain the reader so callers passing real Readers don't hang.
	if r != nil {
		var sent int64
		buf := make([]byte, 32*1024)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				_, _ = body.Write(buf[:n])
				sent += int64(n)
				if onProgress != nil {
					onProgress(sent, totalSize)
				}
			}
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return SendFileResult{}, err
			}
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if result, ok := f.fileSends[key]; ok {
		return result, nil
	}
	id := f.nextMsgID
	f.nextMsgID++
	result := SendFileResult{MsgID: id}
	f.fileSends[key] = result
	f.sentFiles = append(f.sentFiles, SentFile{Peer: peer, Name: name, Caption: caption, Size: totalSize, MsgID: id, RandomID: sendRandomID})
	f.fileBodies[id] = append([]byte(nil), body.Bytes()...)
	f.recordMessageEvent(HistoryMessage{
		PeerKind:     peer.PeerKind(),
		MsgID:        id,
		Date:         0,
		FromID:       f.self,
		Outgoing:     true,
		Text:         caption,
		HasMedia:     true,
		MediaSize:    totalSize,
		DocumentName: name,
	})
	return result, nil
}

func (f *Fake) GetHistory(ctx context.Context, peer InputPeer, minID, offsetID int64, limit int) ([]HistoryMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.readFloodWait > 0 {
		f.readFloodWait--
		return nil, NewFloodWaitError(time.Millisecond)
	}

	if limit <= 0 {
		limit = 100
	}
	out := make([]HistoryMessage, 0, limit)

	// Telegram history is newest-first. minID restricts the lower bound;
	// offsetID pages older than a prior page.
	for i := len(f.history) - 1; i >= 0; i-- {
		m := f.history[i]
		if peer.Kind != "" && m.PeerKind != peer.PeerKind() {
			continue
		}
		if m.ChannelID != 0 && m.ChannelID != peer.ChannelID {
			continue
		}
		if minID > 0 && m.MsgID <= minID {
			continue
		}
		if offsetID > 0 && m.MsgID >= offsetID {
			continue
		}
		out = append(out, m)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (f *Fake) GetFileDocument(ctx context.Context, peer InputPeer, msgID int64) (FileDocument, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.history {
		if m.MsgID != msgID {
			continue
		}
		if !m.HasMedia {
			return FileDocument{}, ErrNotFile
		}
		name := m.DocumentName
		if name == "" {
			name = "tdrive_download"
		}
		thumbs := make([]FileThumb, len(m.Thumbs))
		copy(thumbs, m.Thumbs)
		return FileDocument{MsgID: msgID, Name: name, Size: m.MediaSize, Thumbs: thumbs}, nil
	}
	return FileDocument{}, ErrMessageNotFound
}

func (f *Fake) ResolveDocument(ctx context.Context, peer InputPeer, msgID int64) (DocumentRef, error) {
	_, ref, err := f.ResolveMessageDocument(ctx, peer, msgID)
	return ref, err
}

func (f *Fake) ResolveMessageDocument(ctx context.Context, peer InputPeer, msgID int64) (HistoryMessage, DocumentRef, error) {
	message, err := f.GetChannelMessage(ctx, peer, msgID)
	if err != nil {
		return HistoryMessage{}, DocumentRef{}, err
	}
	if !message.HasMedia || message.MediaSize <= 0 {
		return message, DocumentRef{}, ErrNotFile
	}
	documentID := message.DocumentID
	if documentID == 0 {
		documentID = msgID
	}
	return message, DocumentRef{
		Peer:       peer,
		MsgID:      msgID,
		Size:       message.MediaSize,
		Name:       message.DocumentName,
		DocumentID: documentID,
		AccessHash: message.DocumentAccessHash,
	}, nil
}

// ResolveDocuments mirrors the production batch resolver: refs in msgIDs
// order, failing on the first message that is not a document.
func (f *Fake) ResolveDocuments(ctx context.Context, peer InputPeer, msgIDs []int64) ([]DocumentRef, error) {
	refs := make([]DocumentRef, 0, len(msgIDs))
	for _, msgID := range msgIDs {
		ref, err := f.ResolveDocument(ctx, peer, msgID)
		if err != nil {
			return nil, fmt.Errorf("message %d: %w", msgID, err)
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

func (f *Fake) ReadDocumentRange(ctx context.Context, ref DocumentRef, offset int64, dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	if offset < 0 {
		return 0, fmt.Errorf("tgclient.Fake: negative range offset")
	}
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	default:
	}

	f.mu.Lock()
	body, ok := f.fileBodies[ref.MsgID]
	if ref.Peer.Kind != "" {
		body, ok = f.sourceBodies[sourceBodyKey{ref.Peer.PeerKind(), ref.Peer.ChannelID, ref.MsgID}]
	}
	f.mu.Unlock()
	if !ok {
		return 0, ErrMessageNotFound
	}
	if offset+int64(len(dst)) > int64(len(body)) {
		return 0, io.ErrUnexpectedEOF
	}
	return copy(dst, body[offset:offset+int64(len(dst))]), nil
}

func (f *Fake) DownloadFile(ctx context.Context, peer InputPeer, msgID int64, w io.Writer, onProgress func(done, total int64)) error {
	f.mu.Lock()
	var (
		msg   HistoryMessage
		found bool
	)
	for _, m := range f.history {
		if m.MsgID == msgID {
			msg = m
			found = true
			break
		}
	}
	if !found {
		f.mu.Unlock()
		return ErrMessageNotFound
	}
	if !msg.HasMedia {
		f.mu.Unlock()
		return ErrNotFile
	}
	body := append([]byte(nil), f.fileBodies[msgID]...)
	f.mu.Unlock()

	if len(body) == 0 && msg.MediaSize > 0 {
		return ErrEmptyDocument
	}
	n, err := w.Write(body)
	if onProgress != nil {
		onProgress(int64(n), msg.MediaSize)
	}
	return err
}

func (f *Fake) DownloadFileAt(ctx context.Context, peer InputPeer, msgID int64, w io.WriterAt, baseOffset int64, onProgress func(done, total int64)) error {
	f.mu.Lock()
	var (
		msg   HistoryMessage
		found bool
	)
	for _, m := range f.history {
		if m.MsgID == msgID {
			msg = m
			found = true
			break
		}
	}
	if !found {
		f.mu.Unlock()
		return ErrMessageNotFound
	}
	if !msg.HasMedia {
		f.mu.Unlock()
		return ErrNotFile
	}
	body := append([]byte(nil), f.fileBodies[msgID]...)
	f.mu.Unlock()

	if len(body) == 0 && msg.MediaSize > 0 {
		return ErrEmptyDocument
	}
	n, err := w.WriteAt(body, baseOffset)
	if onProgress != nil {
		onProgress(int64(n), msg.MediaSize)
	}
	return err
}

func (f *Fake) DownloadFileThumbnail(ctx context.Context, peer InputPeer, msgID int64, thumbType string, w io.Writer) error {
	f.mu.Lock()
	var (
		msg   HistoryMessage
		found bool
	)
	for _, m := range f.history {
		if m.MsgID == msgID {
			msg = m
			found = true
			break
		}
	}
	f.mu.Unlock()
	if !found {
		return ErrMessageNotFound
	}
	if !msg.HasMedia {
		return ErrNotFile
	}
	for _, thumb := range msg.Thumbs {
		if thumb.Type == thumbType {
			if len(thumb.Bytes) == 0 {
				return ErrEmptyDocument
			}
			_, err := w.Write(thumb.Bytes)
			return err
		}
	}
	return ErrEmptyDocument
}

func (f *Fake) DeleteMessages(ctx context.Context, peer InputPeer, msgIDs []int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(msgIDs) == 0 {
		return nil
	}
	cp := make([]int64, len(msgIDs))
	copy(cp, msgIDs)
	f.deletedBatch = append(f.deletedBatch, cp)

	doomed := make(map[int64]struct{}, len(msgIDs))
	for _, id := range msgIDs {
		doomed[id] = struct{}{}
		delete(f.fileBodies, id)
	}
	kept := f.history[:0]
	for _, m := range f.history {
		if _, ok := doomed[m.MsgID]; ok {
			continue
		}
		kept = append(kept, m)
	}
	f.history = kept

	f.pts++
	f.events = append(f.events, fakeEvent{pts: f.pts, deleted: cp})
	return nil
}

// MissingMessages reports which of msgIDs are not present in history. Tests
// simulate an out-of-band Telegram delete (bypassing TDrive's own delete
// path) by calling DeleteMessages directly against the fake, which drops the
// entry from history without anything tombstoning the local projection.
func (f *Fake) MissingMessages(ctx context.Context, peer InputPeer, msgIDs []int64) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.missingMessagesCalls++
	present := make(map[int64]struct{}, len(f.history))
	for _, m := range f.history {
		present[m.MsgID] = struct{}{}
	}
	var missing []int64
	for _, id := range msgIDs {
		if _, ok := present[id]; !ok {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

// GetChannelDifference replays the fake's event log, returning events logged
// after pts (at most limit of them). Pts on the result is the pts of the last
// event returned, or the current pts when there is nothing to return. Final
// is true once the replay has caught up to the event log's end.
func (f *Fake) GetChannelDifference(ctx context.Context, peer InputPeer, pts int64, limit int) (ChannelDifference, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.differenceCalls++

	if f.readFloodWait > 0 {
		f.readFloodWait--
		return ChannelDifference{}, NewFloodWaitError(time.Millisecond)
	}
	if f.tooLongDifference > 0 {
		f.tooLongDifference--
		return ChannelDifference{TooLong: true, Final: true, Pts: f.pts}, nil
	}
	if limit <= 0 {
		limit = 100
	}

	var pending []fakeEvent
	for _, ev := range f.events {
		if ev.pts > pts {
			pending = append(pending, ev)
		}
	}
	if len(pending) == 0 {
		return ChannelDifference{Pts: f.pts, Final: true}, nil
	}

	take := pending
	if len(take) > limit {
		take = take[:limit]
	}
	var out ChannelDifference
	for _, ev := range take {
		if ev.msg != nil {
			out.NewMessages = append(out.NewMessages, *ev.msg)
		}
		out.DeletedIDs = append(out.DeletedIDs, ev.deleted...)
	}
	out.Pts = take[len(take)-1].pts
	out.Final = len(take) == len(pending)
	return out, nil
}

// GetChannelPts returns the fake's current channel pts.
func (f *Fake) GetChannelPts(ctx context.Context, peer InputPeer) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fullChannelCalls++
	return f.pts, nil
}

func (f *Fake) ListOwnedBroadcastChannels(context.Context) ([]OwnedBroadcastChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]OwnedBroadcastChannel(nil), f.ownedBroadcast...), nil
}

func (f *Fake) ListJoinedBroadcastChannels(context.Context) ([]JoinedBroadcastChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dialogWalks++
	return append([]JoinedBroadcastChannel(nil), f.joinedBroadcast...), nil
}

func (f *Fake) GetBroadcastChannel(_ context.Context, peer InputPeer) (JoinedBroadcastChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.channelLookups++
	for _, channel := range f.joinedBroadcast {
		if channel.ID == peer.ChannelID {
			return channel, nil
		}
	}
	return JoinedBroadcastChannel{}, ErrChannelUnavailable
}

func (f *Fake) ListMediaSourcePeers(context.Context) ([]SourcePeer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dialogWalks++
	return append([]SourcePeer(nil), f.sourcePeers...), nil
}

func (f *Fake) GetMediaSourcePeer(_ context.Context, peer InputPeer) (SourcePeer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.channelLookups++
	for _, source := range f.sourcePeers {
		if source.ID == peer.ChannelID && source.Kind == peer.PeerKind() &&
			(source.AccessHash == peer.AccessHash || source.Kind == PeerGroup) {
			return source, nil
		}
	}
	for _, source := range f.joinedBroadcast {
		if source.ID == peer.ChannelID && peer.PeerKind() == PeerChannel && source.AccessHash == peer.AccessHash {
			source.Kind = PeerChannel
			return source, nil
		}
	}
	for _, source := range f.publicChannels {
		if source.ID == peer.ChannelID && source.Kind == peer.PeerKind() && source.AccessHash == peer.AccessHash {
			return source, nil
		}
	}
	return SourcePeer{}, ErrChannelUnavailable
}

func (f *Fake) GetJoinedDrivePeer(ctx context.Context, peer InputPeer) (SourcePeer, error) {
	if err := ctx.Err(); err != nil {
		return SourcePeer{}, err
	}
	if peer.ChannelID <= 0 || (peer.PeerKind() != PeerChannel && peer.PeerKind() != PeerSupergroup) {
		return SourcePeer{}, ErrChannelUnavailable
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.channelLookups++
	for _, source := range f.sourcePeers {
		if source.ID == peer.ChannelID && (source.Kind == PeerChannel || source.Kind == PeerSupergroup) &&
			source.AccessHash == peer.AccessHash {
			source.CanPostMedia = !f.postDenied[source.ID]
			return source, nil
		}
	}
	for _, source := range f.joinedBroadcast {
		if source.ID == peer.ChannelID && source.AccessHash == peer.AccessHash {
			source.Kind = PeerChannel
			source.CanPostMedia = !f.postDenied[source.ID]
			return source, nil
		}
	}
	return SourcePeer{}, ErrChannelUnavailable
}

// SetDrivePostAllowed controls the CanPostMedia flag GetJoinedDrivePeer
// reports for a drive channel. Drives are postable unless a test denies it.
func (f *Fake) SetDrivePostAllowed(channelID int64, allowed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.postDenied == nil {
		f.postDenied = make(map[int64]bool)
	}
	if allowed {
		delete(f.postDenied, channelID)
		return
	}
	f.postDenied[channelID] = true
}

func (f *Fake) ResolvePublicChannel(_ context.Context, username string) (SourcePeer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	peer, ok := f.publicChannels[strings.ToLower(username)]
	if !ok {
		return SourcePeer{}, ErrChannelUnavailable
	}
	return peer, nil
}

// TelegramReads counts dialog walks and single-channel lookups, so tests can
// hold paging to its budget.
func (f *Fake) TelegramReads() (dialogWalks, channelLookups int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dialogWalks, f.channelLookups
}

func (f *Fake) DownloadChannelPhoto(_ context.Context, _ InputPeer, photoID int64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.photoDownloads++
	body, ok := f.channelPhotos[photoID]
	if !ok {
		return nil, fmt.Errorf("tgclient.Fake: channel photo %d not found", photoID)
	}
	return bytes.Clone(body), nil
}

func (f *Fake) GetChannelMessage(_ context.Context, peer InputPeer, msgID int64) (HistoryMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, message := range f.history {
		if message.MsgID == msgID && (message.ChannelID == 0 || message.ChannelID == peer.ChannelID) &&
			(peer.Kind == "" || message.PeerKind == peer.PeerKind()) {
			return message, nil
		}
	}
	return HistoryMessage{}, ErrMessageNotFound
}

func (f *Fake) SearchChannelMessages(ctx context.Context, peer InputPeer, query string, offsetID int64, limit int) ([]HistoryMessage, error) {
	history, err := f.GetHistory(ctx, peer, 0, offsetID, len(f.history))
	if err != nil {
		return nil, err
	}
	out := make([]HistoryMessage, 0, min(limit, len(history)))
	for _, message := range history {
		if strings.Contains(strings.ToLower(message.Text), strings.ToLower(query)) {
			out = append(out, message)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

func (f *Fake) CreateBroadcastChannel(_ context.Context, title, about string) (OwnedBroadcastChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.nextChannelID
	f.nextChannelID++
	channel := OwnedBroadcastChannel{
		ID:         id,
		AccessHash: id + 1000,
		Title:      title,
		CreatedAt:  time.Now().Unix(),
	}
	f.channels[id] = fakeChannel{
		Peer:  InputPeer{ChannelID: id, AccessHash: channel.AccessHash},
		Title: title,
		About: about,
	}
	f.ownedBroadcast = append(f.ownedBroadcast, channel)
	return channel, nil
}

func (f *Fake) CreateMegagroup(ctx context.Context, title, about string) (InputPeer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.nextChannelID
	f.nextChannelID++
	peer := InputPeer{ChannelID: id, AccessHash: id + 1000}
	f.channels[id] = fakeChannel{Peer: peer, Title: title, About: about}
	return peer, nil
}

func (f *Fake) ExportInviteLink(ctx context.Context, peer InputPeer, requestNeeded bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	hash := fmt.Sprintf("fake-%d", peer.ChannelID)
	if requestNeeded {
		hash = fmt.Sprintf("approval-%d", peer.ChannelID)
	}
	ch := f.channels[peer.ChannelID]
	f.invites[hash] = InviteInfo{
		RequestNeeded: requestNeeded,
		Title:         ch.Title,
		ChannelID:     peer.ChannelID,
		AccessHash:    peer.AccessHash,
	}
	return "https://t.me/+" + hash, nil
}

func (f *Fake) CheckInvite(ctx context.Context, hash string) (InviteInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	info, ok := f.invites[hash]
	if !ok {
		return InviteInfo{}, fmt.Errorf("tgclient.Fake: invite %q not found", hash)
	}
	return info, nil
}

func (f *Fake) RequestJoin(ctx context.Context, hash string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requestedJoins = append(f.requestedJoins, hash)
	return nil
}

func (f *Fake) JoinByInvite(ctx context.Context, hash string) (InputPeer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	info, ok := f.invites[hash]
	if !ok {
		return InputPeer{}, fmt.Errorf("tgclient.Fake: invite %q not found", hash)
	}
	if info.ChannelID == 0 {
		return InputPeer{}, fmt.Errorf("tgclient.Fake: invite %q has no channel", hash)
	}
	peer := InputPeer{ChannelID: info.ChannelID, AccessHash: info.AccessHash}
	f.channels[peer.ChannelID] = fakeChannel{Peer: peer, Title: info.Title}
	return peer, nil
}

func (f *Fake) LookupChannelTitle(ctx context.Context, peer InputPeer) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch, ok := f.channels[peer.ChannelID]
	if !ok {
		return "", nil
	}
	return ch.Title, nil
}

func (f *Fake) ListJoinRequests(ctx context.Context, peer InputPeer) ([]JoinRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reqs := f.joinRequests[peer.ChannelID]
	out := make([]JoinRequest, len(reqs))
	copy(out, reqs)
	return out, nil
}

func (f *Fake) HideJoinRequest(ctx context.Context, peer InputPeer, userID, accessHash int64, approved bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hiddenRequests = append(f.hiddenRequests, HiddenJoinRequest{Peer: peer, UserID: userID, Approved: approved})
	reqs := f.joinRequests[peer.ChannelID]
	kept := reqs[:0]
	for _, r := range reqs {
		if r.UserID == userID {
			continue
		}
		kept = append(kept, r)
	}
	f.joinRequests[peer.ChannelID] = kept
	return nil
}

func (f *Fake) ResolveDriveChannel(ctx context.Context, channelID int64) (InputPeer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch, ok := f.channels[channelID]
	if !ok {
		return InputPeer{}, fmt.Errorf("tgclient.Fake: channel %d not found", channelID)
	}
	return ch.Peer, nil
}

func (f *Fake) LeaveChannel(ctx context.Context, peer InputPeer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.leftChannels = append(f.leftChannels, peer)
	delete(f.channels, peer.ChannelID)
	return nil
}
