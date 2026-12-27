package auth

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func testToken(ttl time.Duration) *tg.AuthLoginToken {
	return &tg.AuthLoginToken{Token: []byte("synthetic-token"), Expires: int(time.Now().Add(ttl).Unix())}
}

func TestQRRenewalAndApprovalDuringImageDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		dispatcher := tg.NewUpdateDispatcher()
		flow := qrLogin{approved: loginSignals(dispatcher), creds: ImpCredentials{APIID: 42, APIHash: "fixture"}}
		exports, frames := 0, 0
		migrated := false
		flow.export = func(ctx context.Context, request *tg.AuthExportLoginTokenRequest) (tg.AuthLoginTokenClass, error) {
			exports++
			if request.APIID != 42 || request.APIHash != "fixture" {
				t.Fatal("missing API credentials")
			}
			if exports == 3 {
				return &tg.AuthLoginTokenMigrateTo{DCID: 4, Token: []byte("migration")}, nil
			}
			return testToken(30 * time.Second), nil
		}
		flow.migrate = func(ctx context.Context, dc int) error {
			migrated = dc == 4
			return nil
		}
		flow.importToken = func(ctx context.Context, data []byte) (tg.AuthLoginTokenClass, error) {
			if !migrated || string(data) != "migration" {
				t.Fatal("imported without the target DC and migration token")
			}
			return &tg.AuthLoginTokenSuccess{Authorization: &tg.AuthAuthorization{User: &tg.User{ID: 11}}}, nil
		}
		show := func(data []byte, expires time.Time) error {
			frames++
			if !expires.Equal(time.Now().Add(30 * time.Second)) {
				t.Fatal("expiry changed in transit")
			}
			img, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if img.Bounds().Dx() != img.Bounds().Dy() || img.Bounds().Dx() < 100 {
				t.Fatalf("unexpected bounds %v", img.Bounds())
			}
			if r, g, b, a := img.At(0, 0).RGBA(); r != 65535 || g != 65535 || b != 65535 || a != 65535 {
				t.Fatal("missing opaque white quiet zone")
			}
			if frames == 2 {
				for range 2 {
					if err := dispatcher.Handle(t.Context(), &tg.UpdateShort{Update: &tg.UpdateLoginToken{}}); err != nil {
						t.Fatal(err)
					}
				}
			}
			return nil
		}
		result, err := flow.signIn(t.Context(), show)
		if err != nil || result.User.(*tg.User).ID != 11 || frames != 2 || time.Since(started) != 30*time.Second {
			t.Fatalf("approval failed after %v, %d frames: %v", time.Since(started), frames, err)
		}
	})
}

func TestQRFailureStopsRenewal(t *testing.T) {
	for _, tc := range []struct {
		name    string
		respond func(context.Context) (tg.AuthLoginTokenClass, error)
		want    error
		elapsed time.Duration
	}{
		{"pause", func(context.Context) (tg.AuthLoginTokenClass, error) { return testToken(31 * time.Second), nil }, ErrQRTimeout, 5 * time.Minute},
		{"stalled", func(ctx context.Context) (tg.AuthLoginTokenClass, error) { <-ctx.Done(); return nil, ctx.Err() }, context.DeadlineExceeded, 15 * time.Second},
		{"expired", func(context.Context) (tg.AuthLoginTokenClass, error) { return testToken(-time.Second), nil }, nil, 0},
		{"empty", func(context.Context) (tg.AuthLoginTokenClass, error) {
			return &tg.AuthLoginToken{Expires: int(time.Now().Unix() + 20)}, nil
		}, nil, 0},
		{"wrong proof", func(context.Context) (tg.AuthLoginTokenClass, error) { return &tg.AuthLoginTokenSuccess{}, nil }, nil, 0},
		{"invalid DC", func(context.Context) (tg.AuthLoginTokenClass, error) { return &tg.AuthLoginTokenMigrateTo{}, nil }, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				flow := qrLogin{export: func(ctx context.Context, _ *tg.AuthExportLoginTokenRequest) (tg.AuthLoginTokenClass, error) {
					return tc.respond(ctx)
				}}
				_, err := flow.signIn(t.Context(), func([]byte, time.Time) error { return nil })
				if err == nil || tc.want != nil && !errors.Is(err, tc.want) || time.Since(started) != tc.elapsed {
					t.Fatalf("after %v got %v, want failure %v after %v", time.Since(started), err, tc.want, tc.elapsed)
				}
			})
		})
	}
}

func TestQRStopsOnCancelOrDeliveryFailure(t *testing.T) {
	deliveryErr := errors.New("display unavailable")
	for _, want := range []error{context.Canceled, deliveryErr, tgerr.New(420, "FLOOD_WAIT_5")} {
		ctx, cancel := context.WithCancel(t.Context())
		flow := qrLogin{export: func(context.Context, *tg.AuthExportLoginTokenRequest) (tg.AuthLoginTokenClass, error) {
			if tgerr.Is(want, "FLOOD_WAIT") {
				return nil, want
			}
			return testToken(30 * time.Second), nil
		}}
		_, err := flow.signIn(ctx, func([]byte, time.Time) error {
			if want == context.Canceled {
				cancel()
				return nil
			}
			return deliveryErr
		})
		cancel()
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
}
