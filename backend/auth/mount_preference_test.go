package auth

import (
	"os"
	"path/filepath"
	"testing"

	"TDrive/backend/datadir"
)

func TestDesktopMountPreferenceIsBoundToTheVerifiedDrive(t *testing.T) {
	useTemporaryConfigDir(t)
	drive := ChannelS{OwnerID: 9, ChannelID: 12}
	if err := SaveDesktopMountPreference(drive, false); err == nil {
		t.Fatal("saved for an unverified owner")
	}
	if err := saveDriveConfig(drive); err != nil {
		t.Fatal(err)
	}
	if err := SaveDesktopMountPreference(drive, false); err != nil {
		t.Fatal(err)
	}
	if plain, err := DesktopMountPlaintext(drive); err != nil || !plain {
		t.Fatal("choice was lost")
	}
	for _, other := range []ChannelS{{OwnerID: 10, ChannelID: 12}, {OwnerID: 9, ChannelID: 13}, {ChannelID: 12}, {OwnerID: 9}} {
		if plain, err := DesktopMountPlaintext(other); err != nil || plain {
			t.Fatal("an unrelated drive inherited plaintext uploads")
		}
		if err := SaveDesktopMountPreference(other, false); err == nil {
			t.Fatal("saved a stale choice")
		}
	}
	dir, _ := datadir.Dir()
	for _, data := range []string{"", "{}", "null", `{"owner_id":9,"channel_id":12}`, `{"owner_id":9,"channel_id":12,"plaintext_new_files":true}junk`} {
		if err := os.WriteFile(filepath.Join(dir, mountPreferenceFile), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if plain, err := DesktopMountPlaintext(drive); err != nil || plain {
			t.Fatal("invalid preference enabled unencrypted writes")
		}
	}
}
