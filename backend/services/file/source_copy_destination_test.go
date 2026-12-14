package file

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"TDrive/backend/channelsource"
	"TDrive/backend/projection"
	tdsync "TDrive/backend/sync"
	"TDrive/backend/tgclient"
)

func TestSourceCopyPublishesIntoPostableSharedDrive(t *testing.T) {
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	results, err := svc.StartSourceCopies(t.Context(), sharedChannelID, 7, "", []SourceCopyInput{sourceCopyTestInput()}, deps, projection.NewUploadUUID())
	if err != nil || len(results) != 1 {
		t.Fatalf("start shared drive copy = %+v, %v", results, err)
	}
	saved := results[0]
	if saved.Status != sourceCopySaved || saved.Name != "video.mp4" || saved.FileID <= 0 || saved.DriveID != sharedChannelID {
		t.Fatalf("result = %+v, want saved video.mp4 in the shared drive", saved)
	}
	parts, err := projection.MultipartParts(svc.DB, sharedChannelID, saved.FileID)
	if err != nil || len(parts) != 1 || parts[0].Size != 12 || parts[0].MsgID == saved.FileID {
		t.Fatalf("destination parts = %+v, %v", parts, err)
	}
	controls := telegram.SentControls()
	if len(controls) != 1 || controls[0].Peer.ChannelID != sharedChannelID || controls[0].Peer.Kind != tgclient.PeerSupergroup {
		t.Fatalf("commit sends = %+v, want one commit in the shared supergroup", controls)
	}
}

func TestSourceCopyRefusesSharedDriveWithoutPostRight(t *testing.T) {
	for _, test := range []struct {
		name string
		deny func(*sourceCopyTelegram)
	}{
		{name: "posting disabled", deny: func(telegram *sourceCopyTelegram) { telegram.SetDrivePostAllowed(sharedChannelID, false) }},
		{name: "left the drive", deny: func(telegram *sourceCopyTelegram) { telegram.SeedMediaSourcePeers() }},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
			test.deny(telegram)
			results, err := svc.StartSourceCopies(t.Context(), sharedChannelID, 7, "", []SourceCopyInput{sourceCopyTestInput()}, deps, projection.NewUploadUUID())
			var preflight SourceCopyPreflightError
			if !errors.As(err, &preflight) || !errors.Is(err, errCopyDestinationForbidden) || len(results) != 0 {
				t.Fatalf("start = %+v, %v; want a preflight %v", results, err, errCopyDestinationForbidden)
			}
			if telegram.bodyCalls != 0 || len(telegram.SentControls()) != 0 {
				t.Fatalf("refused copy made %d body attempts, %d commits", telegram.bodyCalls, len(telegram.SentControls()))
			}
		})
	}
}

func TestSourceCopyFailsWhenTelegramRefusesTheSharedDriveBody(t *testing.T) {
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	telegram.bodyErr = fmt.Errorf("%w: rpc error code 403: CHAT_SEND_DOCS_FORBIDDEN", tgclient.ErrWriteForbidden)
	results, err := svc.StartSourceCopies(t.Context(), sharedChannelID, 7, "", []SourceCopyInput{sourceCopyTestInput()}, deps, projection.NewUploadUUID())
	if err != nil || len(results) != 1 {
		t.Fatalf("start = %+v, %v", results, err)
	}
	if results[0].Status != sourceCopyFailed || results[0].Message != errCopyDestinationForbidden.Error() {
		t.Fatalf("result = %+v, want failed with %q", results[0], errCopyDestinationForbidden)
	}
	if telegram.bodyCalls != 1 || len(telegram.SentControls()) != 0 {
		t.Fatalf("refused body made %d body attempts, %d commits", telegram.bodyCalls, len(telegram.SentControls()))
	}
}

func TestSourceCopyRechecksSharedDrivePostRightAfterTheCacheExpires(t *testing.T) {
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	now := time.Unix(1234, 0)
	svc.Now = func() time.Time { return now }
	deps.Resolve = func(_ context.Context, source channelsource.CopySource) (tgclient.DocumentRef, error) {
		return tgclient.DocumentRef{
			MsgID: source.MsgID, DocumentID: 100 + source.MsgID, Size: 12, Name: fmt.Sprintf("clip-%d.mp4", source.MsgID),
		}, nil
	}
	telegram.beforeCommit = func(tgclient.InputPeer, int64) {
		// The first file passed its checks; the right is revoked before the next.
		telegram.SetDrivePostAllowed(sharedChannelID, false)
		now = now.Add(copyPostCheckInterval)
		telegram.beforeCommit = nil
	}
	second := sourceCopyTestInput()
	second.Source.MsgID = 9
	results, err := svc.StartSourceCopies(t.Context(), sharedChannelID, 7, "", []SourceCopyInput{sourceCopyTestInput(), second}, deps, projection.NewUploadUUID())
	if err != nil || len(results) != 2 {
		t.Fatalf("start = %+v, %v", results, err)
	}
	if results[0].Status != sourceCopySaved {
		t.Fatalf("first result = %+v, want saved", results[0])
	}
	if results[1].Status != sourceCopyFailed || results[1].Message != errCopyDestinationForbidden.Error() {
		t.Fatalf("second result = %+v, want failed with %q", results[1], errCopyDestinationForbidden)
	}
	if telegram.bodyCalls != 1 || len(telegram.SentControls()) != 1 {
		t.Fatalf("revoked drive saw %d body attempts, %d commits", telegram.bodyCalls, len(telegram.SentControls()))
	}
}

func newSharedDestinationSourceCopyFixture(t *testing.T) (*Service, *sourceCopyTelegram, SourceCopyDependencies) {
	t.Helper()
	svc, telegram, deps := newSourceCopyFixture(t)
	sharedPeer := tgclient.InputPeer{ChannelID: sharedChannelID, Kind: tgclient.PeerSupergroup, AccessHash: 88}
	svc.Peers = sourceCopyTestPeers{personal: tgclient.InputPeer{ChannelID: personalChannelID, AccessHash: 99}, shared: sharedPeer}
	telegram.SeedMediaSourcePeers(tgclient.SourcePeer{Kind: sharedPeer.Kind, ID: sharedPeer.ChannelID, AccessHash: sharedPeer.AccessHash, Title: "Shared"})
	// The Fake records sends without a peer kind, and its history filters by
	// kind, so replay reads the shared drive through a kindless peer.
	replayPeers := sourceCopyTestPeers{
		personal: tgclient.InputPeer{ChannelID: personalChannelID, AccessHash: 99},
		shared:   tgclient.InputPeer{ChannelID: sharedChannelID, AccessHash: sharedPeer.AccessHash},
	}
	deps.Sync = tdsync.NewEngine(svc.DB, telegram, replayPeers).EnsureAuthoritative
	return svc, telegram, deps
}
