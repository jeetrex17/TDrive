package app

import (
	"context"
	"errors"
	"testing"
	"time"

	fileservice "TDrive/backend/services/file"
)

func TestSettleIdleCopyOperationOffersRetryForStrandedJobs(t *testing.T) {
	tests := []struct {
		name    string
		view    fileservice.CopyOperationView
		running bool
		want    string
	}{
		{name: "running operation keeps its stage", view: fileservice.CopyOperationView{FilesPending: 2, Stage: "uploading"}, running: true, want: "uploading"},
		{name: "finished operation keeps its stage", view: fileservice.CopyOperationView{Stage: "done"}, want: "done"},
		{name: "stranded jobs become failed", view: fileservice.CopyOperationView{FilesPending: 1, Stage: "queued"}, want: "failed"},
		{name: "stranded jobs after cancel become canceled", view: fileservice.CopyOperationView{FilesPending: 1, Stage: "queued", CancelRequested: true}, want: "canceled"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := settleIdleCopyOperation(test.view, test.running).Stage; got != test.want {
				t.Fatalf("stage = %q, want %q", got, test.want)
			}
		})
	}
}

func TestTrackSaveCountsMyDriveSavesAsRunning(t *testing.T) {
	work := &sourceCopyWork{}
	first := work.trackSave("batch-1")
	second := work.trackSave("batch-1")
	if !work.isRunning("batch-1") {
		t.Fatal("a My Drive save in progress is not running")
	}
	first()
	first()
	if !work.isRunning("batch-1") {
		t.Fatal("the save stopped counting while a second call still runs")
	}
	second()
	if work.isRunning("batch-1") {
		t.Fatal("the save still counts as running after it returned")
	}
	work.trackSave("")()
	if work.isRunning("") {
		t.Fatal("an empty batch ID was tracked")
	}
}

func TestStartOperationStopsCountingAsRunningBeforeAfterRuns(t *testing.T) {
	work := &sourceCopyWork{}
	runErr := errors.New("worker stopped early")
	release := make(chan struct{})
	afterRunning := make(chan bool, 1)

	done, err := work.startOperation(context.Background(), 7, "op-1", func(context.Context) error {
		<-release
		return runErr
	}, func(context.Context) {
		afterRunning <- work.isRunning("op-1")
	})
	if err != nil {
		t.Fatal(err)
	}
	if !work.isRunning("op-1") {
		t.Fatal("operation is not running while its run is blocked")
	}
	close(release)

	select {
	case err := <-done:
		if !errors.Is(err, runErr) {
			t.Fatalf("done = %v, want %v", err, runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run result was not delivered")
	}
	select {
	case running := <-afterRunning:
		if running {
			t.Fatal("after ran while the operation still counted as running")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("after callback did not run")
	}
}
