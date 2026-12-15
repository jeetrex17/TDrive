package tgclient

import (
	"slices"
	"testing"

	"github.com/gotd/td/tg"
)

func TestMissingFromChannelMessagesRefusesUnconfirmedAnswers(t *testing.T) {
	t.Parallel()

	batch := []int64{1, 2, 3}
	for name, result := range map[string]tg.MessagesMessagesClass{
		"other response type": &tg.MessagesMessages{},
		"inexact":             &tg.MessagesChannelMessages{Inexact: true},
	} {
		if missing, err := missingFromChannelMessages(result, batch); err == nil {
			t.Errorf("%s: missing = %v, want an error instead of reporting files deleted", name, missing)
		}
	}
}

func TestMissingFromChannelMessagesReportsOnlyAbsentIDs(t *testing.T) {
	t.Parallel()

	result := &tg.MessagesChannelMessages{Messages: []tg.MessageClass{
		&tg.Message{ID: 1},
		&tg.MessageEmpty{ID: 2},
		&tg.MessageService{ID: 3},
	}}
	missing, err := missingFromChannelMessages(result, []int64{1, 2, 3, 4})
	if err != nil || !slices.Equal(missing, []int64{2, 4}) {
		t.Fatalf("missing = %v, %v; want [2 4]", missing, err)
	}
}
