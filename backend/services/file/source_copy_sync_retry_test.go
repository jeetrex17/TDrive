package file

import (
	"context"
	"errors"
	"testing"

	"TDrive/backend/channelsource"
	"TDrive/backend/tgclient"
)

func TestSourceCopySharedSyncRetriesAfterTransientFailure(t *testing.T) {
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	telegram.SeedMediaSourcePeers(
		tgclient.SourcePeer{Kind: tgclient.PeerSupergroup, ID: sharedChannelID, AccessHash: 88, Title: "Shared"},
		myDriveCopyPeer(),
	)
	offline := errors.New("network is unreachable")
	syncs := 0
	deps.SyncShared = func(context.Context, int64) error {
		syncs++
		if syncs == 1 {
			return offline
		}
		return nil
	}
	worker, err := svc.newSourceCopyWorker(t.Context(), sharedChannelID, 7, deps)
	if err != nil {
		t.Fatal(err)
	}
	selection := sharedCopySelection{kind: DriveCopyPeerKind, accountID: 7, driveID: personalChannelID}

	if err := worker.ensureSharedProjection(t.Context(), selection); !errors.Is(err, offline) {
		t.Fatalf("first sync error = %v, want the network error", err)
	}
	if err := worker.ensureSharedProjection(t.Context(), selection); err != nil {
		t.Fatalf("sync after a transient failure = %v, want a fresh successful sync", err)
	}
	if err := worker.ensureSharedProjection(t.Context(), selection); err != nil || syncs != 2 {
		t.Fatalf("third call = %v after %d syncs, want the remembered success after 2", err, syncs)
	}
}

func TestSourceCopySharedSyncRemembersRefusedSource(t *testing.T) {
	svc, telegram, deps := newSharedDestinationSourceCopyFixture(t)
	telegram.SeedMediaSourcePeers(
		tgclient.SourcePeer{Kind: tgclient.PeerSupergroup, ID: sharedChannelID, AccessHash: 88, Title: "Shared"},
		myDriveCopyPeer(),
	)
	syncs := 0
	deps.SyncShared = func(context.Context, int64) error {
		syncs++
		return channelsource.ErrCopyNotAllowed
	}
	worker, err := svc.newSourceCopyWorker(t.Context(), sharedChannelID, 7, deps)
	if err != nil {
		t.Fatal(err)
	}
	selection := sharedCopySelection{kind: DriveCopyPeerKind, accountID: 7, driveID: personalChannelID}
	for range 2 {
		if err := worker.ensureSharedProjection(t.Context(), selection); !errors.Is(err, channelsource.ErrCopyNotAllowed) {
			t.Fatalf("refused source error = %v", err)
		}
	}
	if syncs != 1 {
		t.Fatalf("refused source synced %d times, want once", syncs)
	}
}
