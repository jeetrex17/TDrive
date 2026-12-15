package mountadapter

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"TDrive/backend/mountdav"
	"TDrive/backend/mountfs"
	"TDrive/backend/mountwrite"
)

// These tests cover editors that save by first moving or deleting the
// encrypted original and only then writing the new content to its name. With
// new files stored as plaintext, that PUT must not silently replace an
// encrypted document with a plaintext one.

type vacatedFixture struct {
	resolver *fakeResolver
	engine   *fakeEngine
	session  *Session
	now      time.Time
}

func newVacatedFixture(t *testing.T, plaintextNewFiles bool) *vacatedFixture {
	t.Helper()
	fixture := &vacatedFixture{
		resolver: newFakeResolver(
			Node{ObjectID: "f:1", Name: "secret.docx", Kind: mountfs.KindFile, Revision: 3, Encrypted: true},
			Node{ObjectID: "f:2", Name: "~WRL0001.tmp", Kind: mountfs.KindFile, Revision: 1},
			Node{ObjectID: "f:3", Name: "note.txt", Kind: mountfs.KindFile, Revision: 1},
		),
		engine: &fakeEngine{},
		now:    time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
	}
	fixture.session = newTestSession(fixture.resolver, fixture.engine)
	fixture.session.encryptWrites = true
	fixture.session.masterKeys = staticMountKeyProvider(bytes.Repeat([]byte{9}, 32))
	fixture.session.plaintextNewFiles = plaintextNewFiles
	fixture.session.now = func() time.Time { return fixture.now }
	return fixture
}

// rename moves a node in the fake namespace after a successful Move.
func (f *vacatedFixture) rename(t *testing.T, from, to string) {
	t.Helper()
	if _, err := f.session.Move(context.Background(), mountdav.MoveRequest{SourcePath: from, DestinationPath: to}); err != nil {
		t.Fatalf("Move(%s -> %s) error = %v", from, to, err)
	}
	node := f.resolver.byPath[from]
	delete(f.resolver.byPath, from)
	node.Name = to[1:]
	f.resolver.byPath[to] = node
}

func (f *vacatedFixture) put(t *testing.T, path string) mountwrite.EncryptionVersion {
	t.Helper()
	if _, err := f.session.Put(context.Background(), mountdav.PutRequest{Path: path, ContentLength: 5}, bytes.NewReader([]byte("plain"))); err != nil {
		t.Fatalf("Put(%s) error = %v", path, err)
	}
	return f.engine.putRequest.EncryptionVersion
}

func TestPlaintextNewFilesKeepsEncryptionWhenOriginalIsRenamedAwayFirst(t *testing.T) {
	fixture := newVacatedFixture(t, true)
	fixture.rename(t, "/secret.docx", "/secret.docx~")
	fixture.now = fixture.now.Add(2 * time.Second)

	if got := fixture.put(t, "/secret.docx"); got != mountwrite.EncryptionTDE1 {
		t.Fatalf("new copy written to the vacated name: version = %v, want encrypted", got)
	}
}

// A plaintext temporary file renamed into the vacated name stays allowed, as
// documented, so the save does not fail with the original left under its
// backup name.
func TestPlaintextNewFilesAllowsPlaintextRenameIntoVacatedEncryptedName(t *testing.T) {
	fixture := newVacatedFixture(t, true)
	fixture.rename(t, "/secret.docx", "/~WRL0002.tmp")
	calls := fixture.engine.callCount

	_, err := fixture.session.Move(context.Background(), mountdav.MoveRequest{
		SourcePath: "/~WRL0001.tmp", DestinationPath: "/secret.docx",
	})
	if err != nil || fixture.engine.callCount != calls+1 {
		t.Fatalf("plaintext rename into vacated name: error = %v, engine calls = %d; want one engine move", err, fixture.engine.callCount-calls)
	}
}

func TestPlaintextNewFilesStillRefusesPlaintextOverEncrypted(t *testing.T) {
	fixture := newVacatedFixture(t, true)
	_, err := fixture.session.Move(context.Background(), mountdav.MoveRequest{
		SourcePath: "/~WRL0001.tmp", DestinationPath: "/secret.docx", Overwrite: true,
	})
	if !errors.Is(err, mountdav.ErrWriteForbidden) || fixture.engine.callCount != 0 {
		t.Fatalf("plaintext over encrypted: error = %v, engine calls = %d; want forbidden before the engine", err, fixture.engine.callCount)
	}
}

func TestPlaintextNewFilesKeepsEncryptionAfterDeleteAndRecreate(t *testing.T) {
	fixture := newVacatedFixture(t, true)
	if _, err := fixture.session.Delete(context.Background(), mountdav.DeleteRequest{Path: "/secret.docx"}); err != nil {
		t.Fatalf("Delete error = %v", err)
	}
	delete(fixture.resolver.byPath, "/secret.docx")

	if got := fixture.put(t, "/SECRET.docx"); got != mountwrite.EncryptionTDE1 {
		t.Fatalf("recreated file (other case): version = %v, want encrypted", got)
	}
}

func TestPlaintextNewFilesVacatedRecordExpires(t *testing.T) {
	fixture := newVacatedFixture(t, true)
	fixture.rename(t, "/secret.docx", "/archive.docx")
	fixture.now = fixture.now.Add(vacatedEncryptedTTL)

	if got := fixture.put(t, "/secret.docx"); got != mountwrite.EncryptionNone {
		t.Fatalf("file written after the record expired: version = %v, want plaintext", got)
	}
}

func TestPlaintextNewFilesIgnoresVacatedPlaintextNames(t *testing.T) {
	fixture := newVacatedFixture(t, true)
	fixture.rename(t, "/note.txt", "/note.txt~")

	if got := fixture.put(t, "/note.txt"); got != mountwrite.EncryptionNone {
		t.Fatalf("file written to a name a plaintext file left: version = %v, want plaintext", got)
	}
}

func TestDefaultModeDoesNotTrackVacatedNames(t *testing.T) {
	fixture := newVacatedFixture(t, false)
	fixture.rename(t, "/secret.docx", "/~WRL0002.tmp")
	fixture.rename(t, "/~WRL0001.tmp", "/secret.docx")
	if len(fixture.session.vacated) != 0 {
		t.Fatalf("default mode recorded %d vacated names", len(fixture.session.vacated))
	}
}

func TestVacatedRecordsStayBounded(t *testing.T) {
	session := newTestSession(newFakeResolver(), &fakeEngine{})
	session.plaintextNewFiles = true
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	session.now = func() time.Time { return now }
	for index := 0; index < maxVacatedEncrypted+10; index++ {
		session.rememberVacatedEncrypted("/file-" + string(rune('a'+index%26)) + "-" + time.Duration(index).String())
		now = now.Add(time.Millisecond)
	}
	if len(session.vacated) > maxVacatedEncrypted {
		t.Fatalf("vacated records = %d, want at most %d", len(session.vacated), maxVacatedEncrypted)
	}
}
