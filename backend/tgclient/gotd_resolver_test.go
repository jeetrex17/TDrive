package tgclient

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/transport"
)

type testTransport struct{ transport.Conn }
type testResolver struct {
	dcs.Resolver
	calls           []string
	mediaErr        error
	cancel          context.CancelFunc
	mediaDeadline   time.Time
	primaryDeadline time.Time
}

func (r *testResolver) MediaOnly(ctx context.Context, dc int, list dcs.List) (transport.Conn, error) {
	if dc != 5 || !list.Test {
		return nil, errors.New("unexpected DC")
	}
	r.calls = append(r.calls, "media")
	r.mediaDeadline, _ = ctx.Deadline()
	if r.cancel != nil {
		r.cancel()
	}
	if r.mediaErr != nil {
		return nil, r.mediaErr
	}
	return &testTransport{}, nil
}

func (r *testResolver) Primary(ctx context.Context, dc int, list dcs.List) (transport.Conn, error) {
	if dc != 5 || !list.Test {
		return nil, errors.New("unexpected DC")
	}
	r.calls = append(r.calls, "regular")
	r.primaryDeadline, _ = ctx.Deadline()
	return &testTransport{}, nil
}

func TestMediaDialFallback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		failure error
		cancel  bool
		want    []string
	}{
		{"media", nil, false, []string{"media"}},
		{"unreachable", errors.New("offline"), false, []string{"media", "regular"}},
		{"media timeout", context.DeadlineExceeded, false, []string{"media", "regular"}},
		{"caller cancellation", context.Canceled, true, []string{"media"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			r := &testResolver{mediaErr: tc.failure}
			if tc.cancel {
				r.cancel = cancel
			}
			conn, err := (routeResolver{r}).MediaOnly(ctx, 5, dcs.List{Test: true})
			if !slices.Equal(r.calls, tc.want) {
				t.Fatalf("dials %v, want %v", r.calls, tc.want)
			}
			if tc.cancel {
				if conn != nil || !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled dial = %v, %v", conn, err)
				}
				return
			}
			if conn == nil || err != nil {
				t.Fatalf("dial = %v, %v", conn, err)
			}
			if len(tc.want) == 2 && !r.mediaDeadline.Before(r.primaryDeadline) {
				t.Fatal("no time left for fallback")
			}
		})
	}
}

func TestClientDrainingBeforeScopeEnds(t *testing.T) {
	t.Parallel()
	g := &Gotd{conn: newLiveConn(blockingScope(nil))}
	defer g.Close()
	if _, err := g.acquire(t.Context()); !IsTransientTransport(err) || !IsRetryableRead(err) {
		t.Fatalf("expected retryable draining client, got %v", err)
	}
}

func TestFileMediaAddressAvailability(t *testing.T) {
	t.Parallel()
	list := dcs.List{Options: []tg.DCOption{
		{ID: 5}, {ID: 5, MediaOnly: true, CDN: true}, {ID: 4, MediaOnly: true},
	}}
	if mediaAdvertised(list, 5) {
		t.Fatal("a CDN or another data center was reported as a media address")
	}
	if !mediaAdvertised(list, 4) {
		t.Fatal("matching media address was missed")
	}
}
