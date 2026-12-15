package tgclient

import (
	"testing"

	"github.com/gotd/td/tg"
)

func TestExtractMsgIDPrefersTheRandomIDMapping(t *testing.T) {
	t.Parallel()

	updates := &tg.Updates{Updates: []tg.UpdateClass{
		&tg.UpdateNewChannelMessage{Message: &tg.Message{ID: 7}},
		&tg.UpdateMessageID{ID: 42, RandomID: 99},
	}}
	if got := extractMsgID(updates, 99); got != 42 {
		t.Fatalf("extractMsgID = %d, want the mapped id 42", got)
	}

	unmapped := &tg.Updates{Updates: []tg.UpdateClass{
		&tg.UpdateMessageID{ID: 5, RandomID: 1},
		&tg.UpdateNewChannelMessage{Message: &tg.Message{ID: 7}},
	}}
	if got := extractMsgID(unmapped, 99); got != 7 {
		t.Fatalf("extractMsgID without a matching mapping = %d, want 7", got)
	}
}
