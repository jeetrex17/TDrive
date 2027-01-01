package tgclient

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

type routeClient struct {
	primary   *tg.Client
	file      tg.Invoker
	lookupErr error
	lookups   []int
	cdn       telegram.CloseInvoker
	cdnDC     int
}

func (c *routeClient) API() *tg.Client { return c.primary }
func (c *routeClient) FileDC(ctx context.Context, dc int) (tg.Invoker, error) {
	c.lookups = append(c.lookups, dc)
	return c.file, c.lookupErr
}
func (c *routeClient) CDN(ctx context.Context, dc int, max int64) (telegram.CloseInvoker, error) {
	c.cdnDC = dc
	return c.cdn, nil
}

func routeBytes(t *testing.T, payload string) tg.Invoker {
	t.Helper()
	return invokerFunc(func(_ context.Context, req bin.Encoder, result bin.Decoder) error {
		if _, ok := req.(*tg.UploadGetFileRequest); !ok {
			t.Fatalf("unexpected request %T", req)
		}
		var buf bin.Buffer
		if err := (&tg.UploadFile{Type: &tg.StorageFileUnknown{}, Bytes: []byte(payload)}).Encode(&buf); err != nil {
			return err
		}
		return result.Decode(&buf)
	})
}

func TestRangeUsesFileDC(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		dc    int
		setup error
		want  string
	}{
		{"home or remote address chosen by gotd", 5, nil, "media"},
		{"another document DC", 2, nil, "media"},
		{"no known DC", 0, nil, "basic"},
		{"pool unavailable", 4, errors.New("no addresses"), "basic"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &routeClient{primary: tg.NewClient(routeBytes(t, "basic")), file: routeBytes(t, "media"), lookupErr: tc.setup}
			dst := make([]byte, len(tc.want))
			n, err := (&Gotd{}).readDocumentRange(t.Context(), c, DocumentRef{DCID: tc.dc}, 0, dst)
			if err != nil || n != len(dst) || string(dst) != tc.want {
				t.Fatalf("read %q, %d, %v, want %q", dst, n, err, tc.want)
			}
			if (tc.dc == 0 && len(c.lookups) != 0) || (tc.dc > 0 && (len(c.lookups) != 1 || c.lookups[0] != tc.dc)) {
				t.Fatalf("file DC lookups %v for DC %d", c.lookups, tc.dc)
			}
		})
	}
}

func TestRangeNeverRetriesWaitOrCancellationOnPrimary(t *testing.T) {
	t.Parallel()
	for _, failure := range []error{
		context.Canceled,
		context.DeadlineExceeded,
		tgerr.New(420, "FLOOD_WAIT_7"),
		tgerr.New(420, "FLOOD_PREMIUM_WAIT_7"),
		tgerr.New(400, "FILE_REFERENCE_EXPIRED"),
		tgerr.New(303, "FILE_MIGRATE_4"),
	} {
		for _, duringSetup := range []bool{false, true} {
			c := &routeClient{
				primary: tg.NewClient(routeBytes(t, "basic")),
				file:    invokerFunc(func(context.Context, bin.Encoder, bin.Decoder) error { return failure }),
			}
			if duringSetup {
				c.lookupErr = fmt.Errorf("file pool: %w", failure)
			}
			n, err := (&Gotd{}).readDocumentRange(t.Context(), c, DocumentRef{DCID: 2}, 0, make([]byte, 5))
			if n != 0 || !errors.Is(err, failure) {
				t.Fatalf("setup %v: got %d, %v, want %v", duringSetup, n, err, failure)
			}
		}
	}
}

func TestReadWaitType(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"FLOOD_WAIT", "FLOOD_PREMIUM_WAIT"} {
		err := fmt.Errorf("download: %w", tgerr.New(420, kind+"_7"))
		if got := readWaitType(err); got != kind {
			t.Errorf("wait type = %q, want %q", got, kind)
		}
		if d, ok := FloodWaitDuration(normalizeError(err)); !ok || d != 7*time.Second {
			t.Fatalf("normalized wait = %s, %v", d, ok)
		}
	}
	for _, err := range []error{nil, errors.New("private"), tgerr.New(400, "FILE_REFERENCE_EXPIRED")} {
		if got := readWaitType(err); got != "" {
			t.Errorf("unexpected wait type %q", got)
		}
	}
}

type testPoolHandle struct {
	tg.Invoker
	closed bool
}

func (c *testPoolHandle) Close() error {
	c.closed = true
	return nil
}

func TestCDNRedirectUsesCDNForBytesAndPrimaryForHashes(t *testing.T) {
	t.Parallel()
	data := []byte("checked")
	redirect := &tg.UploadFileCDNRedirect{DCID: 9, EncryptionKey: make([]byte, 32), EncryptionIv: make([]byte, 16)}
	encrypted, err := decryptCDNBytes(redirect, data, 0)
	if err != nil {
		t.Fatal(err)
	}
	cdn := &testPoolHandle{Invoker: invokerFunc(func(_ context.Context, in bin.Encoder, out bin.Decoder) error {
		if _, ok := in.(*tg.UploadGetCDNFileRequest); !ok {
			t.Fatalf("unexpected CDN request %T", in)
		}
		var buf bin.Buffer
		if err := (&tg.UploadCDNFile{Bytes: encrypted}).Encode(&buf); err != nil {
			return err
		}
		return out.Decode(&buf)
	})}
	primary := tg.NewClient(invokerFunc(func(_ context.Context, in bin.Encoder, out bin.Decoder) error {
		if _, ok := in.(*tg.UploadGetCDNFileHashesRequest); !ok {
			t.Fatalf("unexpected primary request %T", in)
		}
		hash := sha256.Sum256(data)
		out.(*tg.FileHashVector).Elems = []tg.FileHash{{Limit: len(data), Hash: hash[:]}}
		return nil
	}))
	client := &routeClient{primary: primary, cdn: cdn}
	dst := make([]byte, len(data))
	n, err := (&Gotd{}).readCDNDocumentRange(t.Context(), client, redirect, 0, 4096, dst)
	if err != nil || client.cdnDC != 9 || !cdn.closed || n != len(dst) || string(dst) != string(data) {
		t.Fatalf("DC %d, released %t, read %d %q, %v", client.cdnDC, cdn.closed, n, dst, err)
	}
	encrypted[0] ^= 1
	bad := &testPoolHandle{Invoker: cdn.Invoker}
	corrupt := &routeClient{primary: primary, cdn: bad}
	n, err = (&Gotd{}).readCDNDocumentRange(t.Context(), corrupt, redirect, 0, 4096, dst)
	if err == nil || !bad.closed || n != 0 || string(dst) != string(data) {
		t.Fatalf("corrupt CDN bytes: released %t, read %d %q, %v", bad.closed, n, dst, err)
	}
}

func TestCanceledRangeSkipsPoolLookup(t *testing.T) {
	t.Parallel()
	client := &routeClient{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := (&Gotd{}).downloadAPI(ctx, client, 5)
	if !errors.Is(err, context.Canceled) || len(client.lookups) != 0 {
		t.Fatalf("canceled lookup %v, err %v", client.lookups, err)
	}
}

// Canceling during lazy connection setup can leave the cached pool without
// an available slot. A resumed range should recover without another pause.
func TestRangeRecoversFromStalledPool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &Gotd{}
		c := &routeClient{primary: tg.NewClient(routeBytes(t, "basic"))}
		c.file = invokerFunc(func(ctx context.Context, _ bin.Encoder, _ bin.Decoder) error {
			<-ctx.Done()
			return ctx.Err()
		})
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		read := func(dc int, want string) {
			t.Helper()
			dst := make([]byte, len(want))
			_, err := g.readDocumentRange(ctx, c, DocumentRef{DCID: dc}, 0, dst)
			if err != nil || string(dst) != want {
				t.Fatalf("DC %d read %q, %v, want %q", dc, dst, err, want)
			}
		}
		read(4, "basic")
		c.file = routeBytes(t, "media")
		read(4, "basic")
		read(5, "media")
		c.primary = tg.NewClient(routeBytes(t, "new"))
		read(4, "media")
	})
}

func TestRangeHonorsParentDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &Gotd{}
		c := &routeClient{primary: tg.NewClient(routeBytes(t, "basic"))}
		c.file = invokerFunc(func(ctx context.Context, _ bin.Encoder, _ bin.Decoder) error {
			<-ctx.Done()
			return ctx.Err()
		})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := g.readDocumentRange(ctx, c, DocumentRef{DCID: 4}, 0, make([]byte, 5))
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v", err)
		}
		c.file = routeBytes(t, "media")
		dst := make([]byte, 5)
		if _, err := g.readDocumentRange(t.Context(), c, DocumentRef{DCID: 4}, 0, dst); err != nil || string(dst) != "media" {
			t.Fatalf("later read %q, %v", dst, err)
		}
	})
}
