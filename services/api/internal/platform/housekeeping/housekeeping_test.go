package housekeeping

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunRepeatsEachRoutineUntilCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var ok, failing atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)),
			Routine{Name: "ok", Interval: 5 * time.Millisecond, Run: func(context.Context) (int, error) {
				ok.Add(1)
				return 1, nil
			}},
			// Uma rotina que falha não impede a outra nem as próprias repetições.
			Routine{Name: "falha", Interval: 5 * time.Millisecond, Run: func(context.Context) (int, error) {
				failing.Add(1)
				return 0, errors.New("indisponível")
			}})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for (ok.Load() < 3 || failing.Load() < 3) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if ok.Load() < 3 || failing.Load() < 3 {
		t.Fatalf("execuções: ok=%d falha=%d", ok.Load(), failing.Load())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run não retornou depois do cancelamento")
	}
}
