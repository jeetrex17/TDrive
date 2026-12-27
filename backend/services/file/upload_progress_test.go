package file

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestUploadProgressCoalescesRetriesAcrossParts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := 5
		var got []float64
		svc := &Service{Events: uploadEventFunc(func(event string, args ...any) {
			if event != "upload_progress" || args[0] != id {
				t.Fatalf("unexpected event %q %v", event, args)
			}
			got = append(got, args[1].(float64))
		})}
		progress := uploadProgress{observer: detailedUploadObserver{service: svc}, id: &id, size: 100}
		first := progress.part(0, 60)
		first(20, 60)
		first(35, 60)
		time.Sleep(time.Second)
		first(12, 60)
		first(60, 60)
		second := progress.part(60, 40)
		second(10, 40)
		time.Sleep(time.Second)
		second(15, 40)
		time.Sleep(time.Second)
		second(40, 40)
		if !slices.Equal(got, []float64{20, 60, 75}) {
			t.Fatalf("progress = %v, want monotonic updates without a premature 100%%", got)
		}
	})
}
