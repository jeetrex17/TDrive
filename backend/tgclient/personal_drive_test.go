package tgclient

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/gotd/td/telegram/query/dialogs"
	"github.com/gotd/td/tg"
)

type scriptedDialogsQuery struct {
	responses []tg.MessagesDialogsClass
	errAt     int
	err       error
	calls     []dialogs.Request
}

func (q *scriptedDialogsQuery) Query(_ context.Context, request dialogs.Request) (tg.MessagesDialogsClass, error) {
	q.calls = append(q.calls, request)
	call := len(q.calls)
	if q.err != nil && call == q.errAt {
		return nil, q.err
	}
	if call <= len(q.responses) {
		return q.responses[call-1], nil
	}
	return &tg.MessagesDialogsSlice{}, nil
}

type dialogChannel struct {
	id          int64
	title       string
	creator     bool
	broadcast   bool
	megagroup   bool
	left        bool
	topMessage  int
	createdDate int
	username    string
	protected   bool
	photoID     int64
}

func dialogsPage(rows ...dialogChannel) tg.MessagesDialogsClass {
	result := &tg.MessagesDialogsSlice{Count: len(rows)}
	for _, row := range rows {
		peer := &tg.PeerChannel{ChannelID: row.id}
		var photo tg.ChatPhotoClass = &tg.ChatPhotoEmpty{}
		if row.photoID != 0 {
			photo = &tg.ChatPhoto{PhotoID: row.photoID, DCID: 2}
		}
		result.Dialogs = append(result.Dialogs, &tg.Dialog{
			Peer:       peer,
			TopMessage: row.topMessage,
		})
		result.Chats = append(result.Chats, &tg.Channel{
			ID:         row.id,
			AccessHash: row.id + 1000,
			Title:      row.title,
			Creator:    row.creator,
			Broadcast:  row.broadcast,
			Megagroup:  row.megagroup,
			Left:       row.left,
			Date:       row.createdDate,
			Username:   row.username,
			Noforwards: row.protected,
			Photo:      photo,
		})
		if row.topMessage > 0 {
			result.Messages = append(result.Messages, &tg.Message{
				ID:     row.topMessage,
				PeerID: peer,
				Date:   row.createdDate,
			})
		}
	}
	return result
}

func TestCollectJoinedBroadcastChannelsIncludesArchivedNonOwnersAndProtection(t *testing.T) {
	main := &scriptedDialogsQuery{responses: []tg.MessagesDialogsClass{
		dialogsPage(
			dialogChannel{id: 101, title: "Joined public", broadcast: true, username: "public"},
			dialogChannel{id: 102, title: "Group", megagroup: true},
		),
		&tg.MessagesDialogsSlice{},
	}}
	archive := &scriptedDialogsQuery{responses: []tg.MessagesDialogsClass{
		dialogsPage(
			dialogChannel{id: 101, title: "Duplicate", broadcast: true},
			dialogChannel{id: 103, title: "Protected archive", broadcast: true, protected: true, photoID: 5503},
			dialogChannel{id: 104, title: "Left", broadcast: true, left: true},
		),
		&tg.MessagesDialogsSlice{},
	}}
	got, err := collectJoinedBroadcastChannels(t.Context(), main, archive)
	if err != nil {
		t.Fatal(err)
	}
	want := []JoinedBroadcastChannel{
		{ID: 101, AccessHash: 1101, Title: "Joined public", Username: "public"},
		{ID: 103, AccessHash: 1103, Title: "Protected archive", Protected: true, PhotoID: 5503},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("joined channels = %#v, want %#v", got, want)
	}
}

func TestCollectOwnedBroadcastChannelsPaginatesFiltersAndDeduplicates(t *testing.T) {
	main := &scriptedDialogsQuery{responses: []tg.MessagesDialogsClass{
		dialogsPage(
			dialogChannel{id: 1001, title: "TDrive", creator: true, broadcast: true, topMessage: 90, createdDate: 100},
			dialogChannel{id: 2001, title: "Joined", creator: false, broadcast: true, topMessage: 8, createdDate: 10},
			dialogChannel{id: 2002, title: "Group", creator: true, megagroup: true, topMessage: 8, createdDate: 10},
		),
		dialogsPage(
			dialogChannel{id: 1003, title: "Archive", creator: true, broadcast: true, topMessage: 7, createdDate: 25},
			dialogChannel{id: 2003, title: "Left", creator: true, broadcast: true, left: true, topMessage: 8, createdDate: 10},
		),
		&tg.MessagesDialogsSlice{},
	}}
	archive := &scriptedDialogsQuery{responses: []tg.MessagesDialogsClass{
		dialogsPage(
			dialogChannel{id: 1001, title: "TDrive", creator: true, broadcast: true, topMessage: 90, createdDate: 100},
			dialogChannel{id: 1002, title: "TDrive", creator: true, broadcast: true, createdDate: 50},
		),
		&tg.MessagesDialogsSlice{},
	}}

	got, err := collectOwnedBroadcastChannels(context.Background(), main, archive)
	if err != nil {
		t.Fatalf("collectOwnedBroadcastChannels: %v", err)
	}
	want := []OwnedBroadcastChannel{
		{ID: 1001, AccessHash: 2001, Title: "TDrive", CreatedAt: 100, HasActivity: true},
		{ID: 1003, AccessHash: 2003, Title: "Archive", CreatedAt: 25, HasActivity: true},
		{ID: 1002, AccessHash: 2002, Title: "TDrive", CreatedAt: 50, HasActivity: false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("channels = %#v, want %#v", got, want)
	}
	if len(main.calls) != 3 || len(archive.calls) != 2 {
		t.Fatalf("query calls = main:%d archive:%d, want 3 and 2", len(main.calls), len(archive.calls))
	}
	for _, request := range append(append([]dialogs.Request{}, main.calls...), archive.calls...) {
		if request.Limit != ownedDialogsBatchSize {
			t.Fatalf("request limit = %d, want %d", request.Limit, ownedDialogsBatchSize)
		}
	}
}

func TestCollectOwnedBroadcastChannelsReturnsNoPartialResultsOnFailure(t *testing.T) {
	wantErr := errors.New("dialog lookup failed")
	query := &scriptedDialogsQuery{
		responses: []tg.MessagesDialogsClass{dialogsPage(
			dialogChannel{id: 1001, title: "TDrive", creator: true, broadcast: true, topMessage: 1},
		)},
		errAt: 2,
		err:   wantErr,
	}

	got, err := collectOwnedBroadcastChannels(context.Background(), query)
	if !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want %v", err, wantErr)
	}
	if got != nil {
		t.Fatalf("partial channels returned after failure: %#v", got)
	}
}

func TestFakeOwnedBroadcastChannelsReturnCopies(t *testing.T) {
	fake := NewFake(7)
	fake.SeedOwnedBroadcastChannels(OwnedBroadcastChannel{ID: 1001, Title: "TDrive"})

	first, err := fake.ListOwnedBroadcastChannels(context.Background())
	if err != nil {
		t.Fatalf("first list: %v", err)
	}
	first[0].Title = "mutated"
	second, err := fake.ListOwnedBroadcastChannels(context.Background())
	if err != nil {
		t.Fatalf("second list: %v", err)
	}
	if second[0].Title != "TDrive" {
		t.Fatalf("fake returned aliased state: %#v", second)
	}
}

func TestBroadcastChannelFromAnswersOnlyForAJoinedBroadcast(t *testing.T) {
	t.Parallel()
	peer := InputPeer{ChannelID: 101, AccessHash: 1101}
	answer := func(chats ...tg.ChatClass) tg.MessagesChatsClass { return &tg.MessagesChats{Chats: chats} }
	joined, err := broadcastChannelFrom(answer(&tg.Channel{ID: 101, Broadcast: true, Title: " News ", Noforwards: true,
		Photo: &tg.ChatPhoto{PhotoID: 7}}), peer)
	if err != nil || joined != (JoinedBroadcastChannel{ID: 101, AccessHash: 1101, Title: "News", Protected: true, PhotoID: 7}) {
		t.Fatalf("joined channel = %#v, %v", joined, err)
	}
	for name, chats := range map[string]tg.MessagesChatsClass{
		"left":      answer(&tg.Channel{ID: 101, Broadcast: true, Left: true}),
		"group":     answer(&tg.Channel{ID: 101, Megagroup: true}),
		"forbidden": answer(&tg.ChannelForbidden{ID: 101, Broadcast: true}),
		"missing":   answer(),
	} {
		if _, err := broadcastChannelFrom(chats, peer); !errors.Is(err, ErrChannelUnavailable) {
			t.Errorf("%s: err = %v, want ErrChannelUnavailable", name, err)
		}
	}
}

func TestJoinedChannelReportsWhetherThisAccountCanPostMedia(t *testing.T) {
	t.Parallel()
	withAdmin := func(channel *tg.Channel, rights tg.ChatAdminRights) *tg.Channel {
		channel.SetAdminRights(rights)
		return channel
	}
	withBanned := func(channel *tg.Channel, rights tg.ChatBannedRights) *tg.Channel {
		channel.SetBannedRights(rights)
		return channel
	}
	withDefaults := func(channel *tg.Channel, rights tg.ChatBannedRights) *tg.Channel {
		channel.SetDefaultBannedRights(rights)
		return channel
	}
	for _, test := range []struct {
		name    string
		channel *tg.Channel
		want    bool
	}{
		{"broadcast creator", &tg.Channel{ID: 1, Broadcast: true, Creator: true}, true},
		{"broadcast subscriber", &tg.Channel{ID: 1, Broadcast: true}, false},
		{"broadcast poster", withAdmin(&tg.Channel{ID: 1, Broadcast: true}, tg.ChatAdminRights{PostMessages: true}), true},
		{"broadcast editor", withAdmin(&tg.Channel{ID: 1, Broadcast: true}, tg.ChatAdminRights{EditMessages: true}), false},
		{"group member", &tg.Channel{ID: 1, Megagroup: true}, true},
		{"group left", &tg.Channel{ID: 1, Megagroup: true, Left: true}, false},
		{"group media banned", withBanned(&tg.Channel{ID: 1, Megagroup: true}, tg.ChatBannedRights{SendMedia: true}), false},
		{"group documents banned", withBanned(&tg.Channel{ID: 1, Megagroup: true}, tg.ChatBannedRights{SendDocs: true}), false},
		{"group stickers banned", withBanned(&tg.Channel{ID: 1, Megagroup: true}, tg.ChatBannedRights{SendStickers: true}), true},
		{"group default media off", withDefaults(&tg.Channel{ID: 1, Megagroup: true}, tg.ChatBannedRights{SendMedia: true}), false},
		{"group admin ignores defaults", withAdmin(withDefaults(&tg.Channel{ID: 1, Megagroup: true}, tg.ChatBannedRights{SendMessages: true}), tg.ChatAdminRights{PinMessages: true}), true},
	} {
		if got := joinedChannel(test.channel).CanPostMedia; got != test.want {
			t.Errorf("%s: CanPostMedia = %t, want %t", test.name, got, test.want)
		}
	}
}
