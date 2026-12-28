package mountadapter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tdcrypto "TDrive/backend/crypto"
	"TDrive/backend/mountdav"
	"TDrive/backend/mountfs"
	"TDrive/backend/mountwrite"
	"TDrive/backend/projection"
)

func unlockedMountConfig(resolver Resolver, engine Engine) Config {
	return Config{
		DriveID: testDriveID,
		Policy: DrivePolicy{
			Kind: projection.KindPersonal, Online: true,
			Encrypted: true, EncryptionUnlocked: true,
		},
		MasterKeys: staticMountKeyProvider(bytes.Repeat([]byte{3}, 32)),
		Resolver:   resolver, Engine: engine,
	}
}

func TestMountedFileFormatDependsOnTargetAndPreference(t *testing.T) {
	const content = "synthetic file contents"
	secret := Node{ObjectID: "f:1", Kind: mountfs.KindFile, Name: "secret", Revision: 1, Encrypted: true}
	plain := Node{ObjectID: "f:2", Kind: mountfs.KindFile, Name: "plain", Revision: 2}
	for _, tc := range []struct {
		name, path                       string
		plaintextNewFiles, wantEncrypted bool
	}{
		{"default create", "/new", false, true},
		{"default plain replacement", "/plain", false, true},
		{"default encrypted replacement", "/secret", false, true},
		{"plain create", "/new", true, false},
		{"plain replacement", "/plain", true, false},
		{"protected replacement", "/secret", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := unlockedMountConfig(newFakeResolver(secret, plain), nil)
			remote := &constructorRemote{}
			config.DB = newProjectionDB(t)
			config.StagingRoot = t.TempDir()
			config.Cache = &fakeSnapshotCache{}
			config.Remote = remote
			config.PlaintextNewFiles = tc.plaintextNewFiles
			s, err := New(t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close(context.Background()) })
			if _, err := s.Put(t.Context(), mountdav.PutRequest{
				OperationID: "write-policy", Path: tc.path, ContentLength: int64(len(content)),
			}, strings.NewReader(content)); err != nil {
				t.Fatal(err)
			}
			body := remote.commit.Body
			if body == nil || body.Encrypted != tc.wantEncrypted || remote.upload.Encrypted != tc.wantEncrypted {
				t.Fatalf("wanted encrypted=%t in both hidden body and commit", tc.wantEncrypted)
			}
			if !tc.wantEncrypted {
				if body.EncryptionVersion != mountwrite.EncryptionNone || string(remote.stored) != content {
					t.Fatal("expected plain bytes and metadata")
				}
				return
			}
			var decoded bytes.Buffer
			key, err := config.MasterKeys.Key()
			if err != nil {
				t.Fatal(err)
			}
			defer clear(key)
			if _, err := tdcrypto.DecryptStream(bytes.NewReader(remote.stored), &decoded, key); err != nil {
				t.Fatal(err)
			}
			if body.EncryptionVersion != mountwrite.EncryptionTDE1 || decoded.String() != content {
				t.Fatal("incorrect protected content or metadata")
			}
		})
	}
}

func TestPlaintextChoiceStillRequiresUnlockedVault(t *testing.T) {
	cfg := unlockedMountConfig(newFakeResolver(), &fakeEngine{})
	cfg.PlaintextNewFiles = true
	cfg.MasterKeys = nil
	if _, err := New(t.Context(), cfg); !errors.Is(err, mountwrite.ErrForbidden) {
		t.Fatalf("missing lease: %v", err)
	}
	cfg.Policy.EncryptionUnlocked = false
	if _, err := New(t.Context(), cfg); !errors.Is(err, mountwrite.ErrForbidden) {
		t.Fatalf("locked vault: %v", err)
	}
	cfg.Policy.Encrypted = false
	if _, err := New(t.Context(), cfg); !errors.Is(err, mountwrite.ErrInvalidRequest) {
		t.Fatalf("no vault: %v", err)
	}
}

func TestPlainMoveCannotReplaceEncryptedFile(t *testing.T) {
	for _, plain := range []bool{false, true} {
		t.Run(fmt.Sprintf("plaintext=%t", plain), func(t *testing.T) {
			resolver := newFakeResolver(
				Node{ObjectID: "f:1", Kind: mountfs.KindFile, Name: "secret", Revision: 1, Encrypted: true},
				Node{ObjectID: "f:2", Kind: mountfs.KindFile, Name: "temp", Revision: 1},
			)
			engine := &fakeEngine{}
			cfg := unlockedMountConfig(resolver, engine)
			cfg.PlaintextNewFiles = plain
			s, err := New(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.Move(t.Context(), mountdav.MoveRequest{SourcePath: "/temp", DestinationPath: "/secret", Overwrite: true})
			if !errors.Is(err, mountdav.ErrWriteForbidden) || engine.callCount != 0 {
				t.Fatalf("unsafe move: engine calls=%d, err=%v", engine.callCount, err)
			}
		})
	}
}

func TestResumedPutRequiresOriginalSeedAndClientConditions(t *testing.T) {
	seed := mustETag(t, "f:1", 7, "seed")
	for _, tc := range []struct {
		name         string
		id           string
		revision     uint64
		rejectClient bool
		accept       bool
	}{
		{name: "unchanged", id: "f:1", revision: 7, accept: true},
		{name: "removed"},
		{name: "replaced", id: "f:2", revision: 7},
		{name: "modified", id: "f:1", revision: 8},
		{name: "client condition failed", id: "f:1", revision: 7, rejectClient: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolver := newFakeResolver()
			if tc.id != "" {
				resolver.byPath["/a"] = Node{ObjectID: tc.id, Kind: mountfs.KindFile, Name: "a",
					Revision: tc.revision, ContentHash: "seed", Encrypted: tc.id == "f:1"}
			}
			engine := &fakeEngine{}
			cfg := unlockedMountConfig(resolver, engine)
			cfg.PlaintextNewFiles = true
			s, err := New(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			req := mountdav.PutRequest{Path: "/a", ContentLength: 5, SeedETag: seed}
			if tc.rejectClient {
				req.Conditions.IfNoneMatch = mountdav.ETagConditions{Present: true, Any: true}
			}
			_, err = s.Put(t.Context(), req, strings.NewReader("bytes"))
			if tc.accept {
				if err != nil || engine.putRequest.ExpectedRevision != 7 || engine.putRequest.EncryptionVersion != mountwrite.EncryptionTDE1 {
					t.Fatalf("unchanged encrypted seed failed: %v", err)
				}
			} else if !errors.Is(err, mountdav.ErrWritePreconditionFailed) || engine.callCount != 0 {
				t.Fatalf("unsafe resumed put: engine calls=%d, err=%v", engine.callCount, err)
			}
		})
	}
}

// The projection can show the vacated name before a mutation has finished
// cleanup, or while the result is uncertain. Exercise that window.
type pendingRemoval struct {
	*fakeEngine
	entered chan struct{}
	release chan struct{}
}

func (e *pendingRemoval) Move(ctx context.Context, r mountwrite.MoveRequest) (mountwrite.MutationResult, error) {
	if r.ObjectID == "f:1" {
		close(e.entered)
		<-e.release
		return mountwrite.MutationResult{}, mountwrite.ErrUnavailable
	}
	return e.fakeEngine.Move(ctx, r)
}

func (e *pendingRemoval) HardDelete(context.Context, mountwrite.HardDeleteRequest) (mountwrite.MutationResult, error) {
	close(e.entered)
	<-e.release
	return mountwrite.MutationResult{}, mountwrite.ErrUnavailable
}

func TestProtectedVacancyDuringAndAfterMutation(t *testing.T) {
	for _, op := range []string{"move", "delete"} {
		t.Run(op, func(t *testing.T) {
			dir := Node{ObjectID: "d:1", Name: "Docs", Kind: mountfs.KindDirectory, Revision: 1}
			resolver := newFakeResolver(dir,
				Node{ObjectID: "f:1", ParentID: dir.ObjectID, Name: "résumé", Kind: mountfs.KindFile, Revision: 1, Encrypted: true},
				Node{ObjectID: "f:2", Name: "temp", Kind: mountfs.KindFile, Revision: 1})
			engine := &pendingRemoval{&fakeEngine{}, make(chan struct{}), make(chan struct{})}
			cfg := unlockedMountConfig(resolver, engine)
			cfg.PlaintextNewFiles = true
			s, err := New(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				var err error
				if op == "move" {
					_, err = s.Move(t.Context(), mountdav.MoveRequest{SourcePath: "/Docs/résumé", DestinationPath: "/old"})
				} else {
					_, err = s.Delete(t.Context(), mountdav.DeleteRequest{Path: "/Docs/résumé"})
				}
				done <- err
			}()
			select {
			case <-engine.entered:
			case err := <-done:
				t.Fatalf("mutation ended before projection: %v", err)
			}
			delete(resolver.byPath, "/Docs/résumé")
			_, writeErr := s.Put(t.Context(), mountdav.PutRequest{Path: "/Docs/RÉSUMÉ", ContentLength: 1}, strings.NewReader("x"))
			close(engine.release)
			if err := <-done; !errors.Is(err, mountdav.ErrWriteUnavailable) {
				t.Fatal(err)
			}
			if writeErr != nil || engine.putRequest.EncryptionVersion != mountwrite.EncryptionTDE1 {
				t.Fatalf("recreate during %s was not protected: %v", op, writeErr)
			}
			resolver.byPath["/Renamed"] = dir
			resolver.byPath["/Docs"] = Node{ObjectID: "d:2", Name: "Docs", Kind: mountfs.KindDirectory, Revision: 1}
			_, err = s.Move(t.Context(), mountdav.MoveRequest{SourcePath: "/temp", DestinationPath: "/Renamed/re\u0301sume\u0301", Overwrite: true})
			if !errors.Is(err, mountdav.ErrWriteForbidden) {
				t.Fatalf("plaintext move into protected name: %v", err)
			}
			_, err = s.Put(t.Context(), mountdav.PutRequest{Path: "/Docs/résumé", ContentLength: 1}, strings.NewReader("x"))
			if err != nil || engine.putRequest.EncryptionVersion != mountwrite.EncryptionNone || len(engine.putRequest.MasterKey) != 0 {
				t.Fatalf("unrelated parent got protected or carried a key: %v", err)
			}
		})
	}
}

func TestGuardSaturationPreservesProtection(t *testing.T) {
	resolver := newFakeResolver(Node{ObjectID: "f:1", Kind: mountfs.KindFile, Name: "temp", Revision: 1})
	engine := &fakeEngine{}
	cfg := unlockedMountConfig(resolver, engine)
	cfg.PlaintextNewFiles = true
	s, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxProtectedNames + 1 {
		name := fmt.Sprintf("secret-%d", i)
		resolver.byPath["/"+name] = Node{ObjectID: "f:2", Kind: mountfs.KindFile, Name: name, Revision: 1, Encrypted: true}
		if _, err := s.Delete(t.Context(), mountdav.DeleteRequest{Path: "/" + name}); err != nil {
			t.Fatal(err)
		}
		delete(resolver.byPath, "/"+name)
	}
	for _, path := range []string{"/secret-0", fmt.Sprintf("/secret-%d", maxProtectedNames)} {
		_, err := s.Put(t.Context(), mountdav.PutRequest{Path: path, ContentLength: 1}, strings.NewReader("x"))
		if err != nil || engine.putRequest.EncryptionVersion != mountwrite.EncryptionTDE1 {
			t.Fatalf("protection lost after saturation for %q: %v", path, err)
		}
		_, err = s.Move(t.Context(), mountdav.MoveRequest{SourcePath: "/temp", DestinationPath: path})
		if !errors.Is(err, mountdav.ErrWriteForbidden) {
			t.Fatalf("plain move after saturation: %v", err)
		}
	}
}
