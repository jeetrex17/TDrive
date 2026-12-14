package file

import (
	"context"
	"errors"
	"slices"
	"testing"

	"TDrive/backend/channelsource"
	"TDrive/backend/projection"
	"TDrive/backend/tgclient"
)

func TestResolveSharedCopyUsesManagedPartOrder(t *testing.T) {
	svc, db, fake, _ := newTestService(t)
	setSharedCopyPeer(svc, fake)
	first := sharedCopyMessage(17, 150, 3)
	second := sharedCopyMessage(16, 151, 4)
	fake.SeedHistory(first, second)
	for index, message := range []tgclient.HistoryMessage{first, second} {
		project(t, db, sharedChannelID, message.MsgID, 8, projection.Op{
			Type: projection.OpFilePart, UploadUUID: "shared-parts", PartIndex: index, FileSize: message.MediaSize,
		})
	}
	project(t, db, sharedChannelID, 23, 8, projection.Op{
		Type: projection.OpFileManifest, UploadUUID: "shared-parts", PartCount: 2, Name: "full.mov", FileSize: 7,
	})
	source := channelsource.CopySource{
		PeerKind: SharedCopyPeerKind, PeerID: sharedChannelID, MsgID: 23, AccountID: 7, Generation: "1", Identity: "managed",
	}
	got, err := svc.ResolveSharedCopy(t.Context(), source)
	if err != nil || got.Name != "full.mov" || !slices.Equal(got.Parts, []int64{17, 16}) {
		t.Fatalf("resolve file = %+v, %v", got, err)
	}
	ref, err := svc.ResolveSharedCopyPart(t.Context(), source, 16)
	if err != nil || ref.DocumentID != 151 || ref.Size != 4 || ref.Name != "full.mov" || ref.Peer.ChannelID != sharedChannelID {
		t.Fatalf("resolve part = %+v, %v", ref, err)
	}
	if _, err := svc.ResolveSharedCopyPart(t.Context(), source, 23); !errors.Is(err, channelsource.ErrCopyChanged) {
		t.Fatalf("resolve manifest as part: %v", err)
	}
	source.Generation = "2"
	if _, err := svc.ResolveSharedCopyPart(t.Context(), source, 16); !errors.Is(err, channelsource.ErrCopyChanged) {
		t.Fatalf("resolve a stale revision: %v", err)
	}
}

func TestResolveSharedCopyAllowsOtherMembersRawDocuments(t *testing.T) {
	svc, _, fake, actor := newTestService(t)
	peer := setSharedCopyPeer(svc, fake)
	message := sharedCopyMessage(31, 99, 5)
	fake.SeedHistory(message)
	source := channelsource.CopySource{
		PeerKind: SharedCopyPeerKind, PeerID: sharedChannelID, MsgID: 31, AccountID: 7, Generation: "0",
		Identity: tgclient.SharedRawCopyIdentity(message),
	}
	got, err := svc.ResolveSharedCopy(t.Context(), source)
	if err != nil || got.Name != "member.mov" || !slices.Equal(got.Parts, []int64{31}) {
		t.Fatalf("resolve raw file from another member = %+v, %v", got, err)
	}
	peer.Protected = true
	fake.SeedMediaSourcePeers(peer)
	if _, err := svc.ResolveSharedCopyPart(t.Context(), source, 31); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
		t.Fatalf("resolve from newly protected group: %v", err)
	}
	fake.SeedMediaSourcePeers()
	if _, err := svc.ResolveSharedCopyPart(t.Context(), source, 31); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
		t.Fatalf("resolve with membership lost: %v", err)
	}
	peer.Protected = false
	fake.SeedMediaSourcePeers(peer)
	*actor = 8
	if _, err := svc.ResolveSharedCopyPart(t.Context(), source, 31); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
		t.Fatalf("resolve from wrong account: %v", err)
	}
}

func TestResolveSharedCopyRequiresBroadcastMembership(t *testing.T) {
	svc, _, fake, _ := newTestService(t)
	peer := tgclient.SourcePeer{Kind: tgclient.PeerChannel, ID: sharedChannelID, AccessHash: 88}
	svc.Peers = testPeerResolver{peer: tgclient.InputPeer{ChannelID: peer.ID, AccessHash: peer.AccessHash}}
	fake.SeedMediaSourcePeers(peer)
	fake.SeedPublicChannel("shared", peer)

	message := sharedCopyMessage(31, 99, 5)
	message.PeerKind = tgclient.PeerChannel
	fake.SeedHistory(message)
	source := channelsource.CopySource{
		PeerKind: SharedCopyPeerKind, PeerID: peer.ID, MsgID: message.MsgID, AccountID: 7, Generation: "0",
		Identity: tgclient.SharedRawCopyIdentity(message),
	}
	ref, err := svc.ResolveSharedCopyPart(t.Context(), source, message.MsgID)
	if err != nil || ref.Peer.PeerKind() != tgclient.PeerChannel || ref.DocumentID != message.DocumentID {
		t.Fatalf("resolve joined broadcast attachment = %+v, %v", ref, err)
	}

	fake.SeedMediaSourcePeers()
	if _, err := svc.ResolveSharedCopyPart(t.Context(), source, message.MsgID); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
		t.Fatalf("resolve public broadcast attachment after leaving: %v", err)
	}
}

func TestResolveSharedCopyRejectsHiddenAndRestrictedBodies(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*tgclient.HistoryMessage)
	}{
		{"no forwards", func(message *tgclient.HistoryMessage) { message.NoForwards = true }},
		{"media TTL", func(message *tgclient.HistoryMessage) { message.TTLSeconds = 60 }},
		{"message auto delete", func(message *tgclient.HistoryMessage) { message.AutoDeleteSeconds = 3600 }},
		{"paid attachment", func(message *tgclient.HistoryMessage) { message.Paid = true }},
		{"restricted attachment", func(message *tgclient.HistoryMessage) { message.Restricted = true }},
		{"native photo", func(message *tgclient.HistoryMessage) { message.NativePhoto = true }},
		{"hidden part caption", func(message *tgclient.HistoryMessage) {
			message.Text = projection.Format(projection.Op{Type: projection.OpFilePart, UploadUUID: "private-body", FileSize: 5})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, _, fake, _ := newTestService(t)
			setSharedCopyPeer(svc, fake)
			message := sharedCopyMessage(31, 99, 5)
			identity := tgclient.SharedRawCopyIdentity(message)
			test.edit(&message)
			fake.SeedHistory(message)
			source := channelsource.CopySource{
				PeerKind: SharedCopyPeerKind, PeerID: sharedChannelID, MsgID: 31, AccountID: 7, Generation: "0", Identity: identity,
			}
			if _, err := svc.ResolveSharedCopyPart(t.Context(), source, 31); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
				t.Fatalf("resolve disallowed attachment: %v", err)
			}
		})
	}
}

func TestResolveSharedCopyRechecksProjectionAfterDocumentRead(t *testing.T) {
	svc, db, fake, _ := newTestService(t)
	setSharedCopyPeer(svc, fake)
	message := sharedCopyMessage(31, 99, 5)
	fake.SeedHistory(message)
	svc.TG = mutatingSharedCopyClient{Fake: fake, mutate: func() {
		project(t, db, sharedChannelID, 31, 8, projection.Op{Type: projection.OpFileUpload, Name: "adopted.mov", FileSize: 5})
	}}
	source := channelsource.CopySource{
		PeerKind: SharedCopyPeerKind, PeerID: sharedChannelID, MsgID: 31, AccountID: 7, Generation: "0",
		Identity: tgclient.SharedRawCopyIdentity(message),
	}
	if _, err := svc.ResolveSharedCopyPart(t.Context(), source, 31); !errors.Is(err, channelsource.ErrCopyChanged) {
		t.Fatalf("resolve became managed in flight: %v", err)
	}
}

func TestResolveSharedCopyRejectsReplacedRawAttachment(t *testing.T) {
	svc, _, fake, _ := newTestService(t)
	setSharedCopyPeer(svc, fake)
	original := sharedCopyMessage(31, 99, 5)
	replacement := sharedCopyMessage(31, 100, 5)
	fake.SeedHistory(replacement)
	source := channelsource.CopySource{
		PeerKind: SharedCopyPeerKind, PeerID: sharedChannelID, MsgID: original.MsgID, AccountID: 7, Generation: "0",
		Identity: tgclient.SharedRawCopyIdentity(original),
	}
	if _, err := svc.ResolveSharedCopy(t.Context(), source); !errors.Is(err, channelsource.ErrCopyChanged) {
		t.Fatalf("resolve replaced attachment with the same message ID and size: %v", err)
	}
	source.Identity = "raw"
	if err := ValidateSharedCopySource(source); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
		t.Fatalf("validate loose selection without an attachment identity: %v", err)
	}
}

func TestResolveSharedCopyRejectsEncryptedFilesAndPersonalDriveSources(t *testing.T) {
	svc, db, fake, _ := newTestService(t)
	setSharedCopyPeer(svc, fake)
	project(t, db, sharedChannelID, 31, 8, projection.Op{
		Type: projection.OpFileUpload, Name: "locked.mov", FileSize: 10, Encrypted: true,
		EncryptionVersion: 1, PlaintextSize: 5,
	})
	source := channelsource.CopySource{
		PeerKind: SharedCopyPeerKind, PeerID: sharedChannelID, MsgID: 31, AccountID: 7, Generation: "1", Identity: "managed",
	}
	if _, err := svc.ResolveSharedCopy(t.Context(), source); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
		t.Fatalf("resolve encrypted shared file: %v", err)
	}
	source.PeerID = personalChannelID
	if _, err := svc.ResolveSharedCopy(t.Context(), source); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
		t.Fatalf("resolve personal drive as a shared source: %v", err)
	}
}

func TestResolveDriveCopyReadsManagedMyDriveFile(t *testing.T) {
	svc, db, fake, _ := newTestService(t)
	fake.SeedMediaSourcePeers(myDriveCopyPeer())
	message := myDriveCopyMessage(31, 99, 5)
	fake.SeedHistory(message)
	project(t, db, personalChannelID, message.MsgID, 7, projection.Op{Type: projection.OpFileUpload, Name: "notes.pdf", FileSize: 5})
	source := channelsource.CopySource{
		PeerKind: DriveCopyPeerKind, PeerID: personalChannelID, MsgID: 31, AccountID: 7, Generation: "1", Identity: "managed",
	}
	got, err := svc.ResolveSharedCopy(t.Context(), source)
	if err != nil || got.Name != "notes.pdf" || !slices.Equal(got.Parts, []int64{31}) {
		t.Fatalf("resolve My Drive file = %+v, %v", got, err)
	}
	ref, err := svc.ResolveSharedCopyPart(t.Context(), source, 31)
	if err != nil || ref.DocumentID != 99 || ref.Size != 5 || ref.Name != "notes.pdf" ||
		ref.Peer.ChannelID != personalChannelID || ref.Peer.PeerKind() != tgclient.PeerChannel {
		t.Fatalf("resolve My Drive part = %+v, %v", ref, err)
	}

	shared := source
	shared.PeerKind = SharedCopyPeerKind
	if _, err := svc.ResolveSharedCopy(t.Context(), shared); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
		t.Fatalf("resolve My Drive through the shared-drive kind: %v", err)
	}
	svc.PersonalChannelID = func() int64 { return personalChannelID + 1 }
	if _, err := svc.ResolveSharedCopyPart(t.Context(), source, 31); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
		t.Fatalf("resolve a My Drive that is no longer current: %v", err)
	}
	svc.PersonalChannelID = func() int64 { return personalChannelID }
	source.Generation = "2"
	if _, err := svc.ResolveSharedCopyPart(t.Context(), source, 31); !errors.Is(err, channelsource.ErrCopyChanged) {
		t.Fatalf("resolve a stale My Drive revision: %v", err)
	}
}

func TestDriveCopySourceAcceptsSharedDrivesButOnlyManagedFiles(t *testing.T) {
	svc, db, fake, _ := newTestService(t)
	setSharedCopyPeer(svc, fake)
	message := sharedCopyMessage(31, 99, 5)
	fake.SeedHistory(message)
	project(t, db, sharedChannelID, message.MsgID, 8, projection.Op{Type: projection.OpFileUpload, Name: "member.mov", FileSize: 5})
	source := channelsource.CopySource{
		PeerKind: DriveCopyPeerKind, PeerID: sharedChannelID, MsgID: 31, AccountID: 7, Generation: "1", Identity: "managed",
	}
	got, err := svc.ResolveSharedCopy(t.Context(), source)
	if err != nil || got.Name != "member.mov" || !slices.Equal(got.Parts, []int64{31}) {
		t.Fatalf("resolve shared file through the drive kind = %+v, %v", got, err)
	}
	source.Generation, source.Identity = "0", tgclient.SharedRawCopyIdentity(message)
	if err := ValidateSharedCopySource(source); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
		t.Fatalf("validate a loose attachment through the drive kind: %v", err)
	}
}

func TestResolveDriveCopyRejectsEncryptedMyDriveFile(t *testing.T) {
	svc, db, fake, _ := newTestService(t)
	fake.SeedMediaSourcePeers(myDriveCopyPeer())
	project(t, db, personalChannelID, 31, 7, projection.Op{
		Type: projection.OpFileUpload, Name: "locked.pdf", FileSize: 10, Encrypted: true,
		EncryptionVersion: 1, PlaintextSize: 5,
	})
	source := channelsource.CopySource{
		PeerKind: DriveCopyPeerKind, PeerID: personalChannelID, MsgID: 31, AccountID: 7, Generation: "1", Identity: "managed",
	}
	if _, err := svc.ResolveSharedCopy(t.Context(), source); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
		t.Fatalf("resolve encrypted My Drive file: %v", err)
	}
}

func TestSourceCopyCopiesMyDriveFileIntoSharedDrive(t *testing.T) {
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	telegram.SeedMediaSourcePeers(
		tgclient.SourcePeer{Kind: tgclient.PeerSupergroup, ID: sharedChannelID, AccessHash: 88, Title: "Shared"},
		myDriveCopyPeer(),
	)
	syncedSources := 0
	deps.SyncShared = func(_ context.Context, channelID int64) error {
		if channelID != personalChannelID {
			t.Errorf("synced source drive %d, want My Drive", channelID)
		}
		syncedSources++
		return nil
	}
	message := myDriveCopyMessage(31, 99, 5)
	telegram.SeedHistory(message)
	project(t, svc.DB, personalChannelID, message.MsgID, 7, projection.Op{Type: projection.OpFileUpload, Name: "notes.pdf", FileSize: 5})
	input := SourceCopyInput{Source: channelsource.CopySource{
		AccountID: 7, PeerKind: DriveCopyPeerKind, PeerID: personalChannelID, MsgID: 31, Generation: "1", Identity: "managed",
	}}

	results, err := svc.StartSourceCopies(t.Context(), sharedChannelID, 7, "", []SourceCopyInput{input}, deps, projection.NewUploadUUID())
	if err != nil || len(results) != 1 {
		t.Fatalf("start My Drive copy = %+v, %v", results, err)
	}
	saved := results[0]
	if saved.Status != sourceCopySaved || saved.Name != "notes.pdf" || saved.FileID <= 0 || saved.DriveID != sharedChannelID {
		t.Fatalf("result = %+v, want notes.pdf saved in the shared drive", saved)
	}
	if syncedSources != 1 || telegram.bodyCalls != 1 {
		t.Fatalf("source syncs = %d, body sends = %d; want one each", syncedSources, telegram.bodyCalls)
	}
	parts, err := projection.MultipartParts(svc.DB, sharedChannelID, saved.FileID)
	if err != nil || len(parts) != 1 || parts[0].Size != 5 {
		t.Fatalf("destination parts = %+v, %v", parts, err)
	}
	body, err := telegram.GetChannelMessage(t.Context(), tgclient.InputPeer{ChannelID: sharedChannelID, AccessHash: 88}, parts[0].MsgID)
	if err != nil || body.DocumentID != message.DocumentID {
		t.Fatalf("destination body = %+v, %v; want document %d", body, err, message.DocumentID)
	}
	if !projection.FileExists(svc.DB, personalChannelID, message.MsgID) {
		t.Fatal("copy mutated the My Drive original")
	}
}

func myDriveCopyPeer() tgclient.SourcePeer {
	return tgclient.SourcePeer{Kind: tgclient.PeerChannel, ID: personalChannelID, AccessHash: 99, Title: "Personal"}
}

func myDriveCopyMessage(messageID, documentID, size int64) tgclient.HistoryMessage {
	return tgclient.HistoryMessage{
		PeerKind: tgclient.PeerChannel, ChannelID: personalChannelID, MsgID: messageID, FromID: 7,
		HasMedia: true, DocumentID: documentID, DocumentName: "upload.bin", MediaSize: size,
	}
}

func setSharedCopyPeer(svc *Service, fake *tgclient.Fake) tgclient.SourcePeer {
	peer := tgclient.SourcePeer{Kind: tgclient.PeerSupergroup, ID: sharedChannelID, AccessHash: 88}
	svc.Peers = testPeerResolver{peer: tgclient.InputPeer{ChannelID: sharedChannelID, AccessHash: peer.AccessHash}}
	fake.SeedMediaSourcePeers(peer)
	return peer
}

func sharedCopyMessage(messageID, documentID, size int64) tgclient.HistoryMessage {
	return tgclient.HistoryMessage{
		PeerKind: tgclient.PeerSupergroup, ChannelID: sharedChannelID, MsgID: messageID, FromID: 8,
		HasMedia: true, DocumentID: documentID, DocumentName: "member.mov", MediaSize: size,
	}
}

type mutatingSharedCopyClient struct {
	*tgclient.Fake
	mutate func()
}

func (client mutatingSharedCopyClient) ResolveMessageDocument(ctx context.Context, peer tgclient.InputPeer, msgID int64) (tgclient.HistoryMessage, tgclient.DocumentRef, error) {
	message, ref, err := client.Fake.ResolveMessageDocument(ctx, peer, msgID)
	if err == nil {
		client.mutate()
	}
	return message, ref, err
}
