package mountcontroller

import (
	"errors"
	"testing"
)

func TestMountPinsNewFileChoiceWithoutChangingVault(t *testing.T) {
	t.Parallel()
	for _, multi := range []bool{false, true} {
		name := "single"
		if multi {
			name = "aggregate"
		}
		t.Run(name, func(t *testing.T) {
			writer := &fakeWriterBuilder{session: &recordingAggregateWriter{}}
			keys := &fakeMountKeyLeaser{lease: &fakeMountKeyLease{key: make([]byte, 32)}}
			controller := newTestController(t, Dependencies{
				Filesystems: newSelectionFilesystemBuilder(t),
				Writers:     writer, Keys: keys,
				Endpoint:  &fakeEndpoint{endpoint: testEndpoint},
				Connector: &fakeConnector{},
			})
			drives := []Drive{{ID: 11, Kind: DriveKindPersonal, Encrypted: true, EncryptionUnlocked: true}}
			if multi {
				drives = append([]Drive{{ID: 22, Kind: DriveKindShared}}, drives...)
			}
			choice := StartOptions{PlaintextNewFiles: true}
			status, err := controller.StartDrives(t.Context(), drives, choice)
			if err != nil || !status.Mounted || !status.DriveEncrypted || !status.PlaintextNewFiles {
				t.Fatalf("mounted status = %#v, %v", status, err)
			}
			if !writer.drive.Encrypted || !writer.plaintextNewFiles || keys.calls != 1 {
				t.Fatalf("writer drive=%+v, plaintext=%v, leases=%d", writer.drive, writer.plaintextNewFiles, keys.calls)
			}
			if _, err := controller.StartDrives(t.Context(), drives, choice); err != nil || writer.buildCalls != 1 {
				t.Fatalf("duplicate start created a second writer: %v", err)
			}
			if _, err := controller.StartDrives(t.Context(), drives, StartOptions{}); !errors.Is(err, ErrConflict) {
				t.Fatalf("changed choice accepted while mounted: %v", err)
			}
			if !controller.Status().PlaintextNewFiles || keys.lease.closeCalls != 0 {
				t.Fatal("conflict changed the mounted session")
			}
			if _, err := controller.Stop(t.Context()); err != nil || keys.lease.closeCalls != 1 {
				t.Fatalf("failed to release on eject: %v", err)
			}
		})
	}
}

func TestPlaintextChoiceRequiresWritableUnlockedVault(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		drive Drive
		mode  Mode
		want  error
	}{
		{"shared", Drive{ID: 22, Kind: DriveKindShared}, ModeAuto, ErrInvalidConfiguration},
		{"no vault", personalDrive(), ModeAuto, ErrInvalidConfiguration},
		{"locked", Drive{ID: 11, Kind: DriveKindPersonal, Encrypted: true}, ModeAuto, ErrEncryptionPasswordRequired},
		{"read only", Drive{ID: 11, Kind: DriveKindPersonal, Encrypted: true, EncryptionUnlocked: true}, ModeReadOnly, ErrInvalidConfiguration},
	} {
		t.Run(test.name, func(t *testing.T) {
			writer := &fakeWriterBuilder{session: &recordingAggregateWriter{}}
			controller := newTestController(t, Dependencies{Writers: writer, Filesystems: newSelectionFilesystemBuilder(t), Endpoint: &fakeEndpoint{endpoint: testEndpoint}, Connector: &fakeConnector{}})
			_, err := controller.Start(t.Context(), test.drive, StartOptions{Mode: test.mode, PlaintextNewFiles: true})
			if !errors.Is(err, test.want) || writer.buildCalls != 0 {
				t.Fatalf("start = %v, writer builds = %d", err, writer.buildCalls)
			}
		})
	}
}
