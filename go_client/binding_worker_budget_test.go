package main

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"
)

func TestBindingBudgetKeepsFirstWorkerAndResumesExtraWorkers(t *testing.T) {
	var updates bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&updates)
	t.Cleanup(func() { log.SetOutput(writer) })

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var budget bindingClientBudget
	budget.apply(3)
	low, releaseLow := budget.acquire(ctx, 1)
	defer releaseLow()
	high, releaseHigh := budget.acquire(ctx, 3)
	budget.apply(1)
	if low.Err() != nil || high.Err() == nil {
		t.Fatal("scaling down failed to preserve the first worker and stop the surplus worker")
	}
	releaseHigh()
	resumed := make(chan bool, 1)
	go func() {
		sctx, release := budget.acquire(ctx, 3)
		defer release()
		resumed <- sctx.Err() == nil
	}()
	select {
	case <-resumed:
		t.Fatal("surplus worker was admitted before capacity increased")
	case <-time.After(20 * time.Millisecond):
	}
	budget.apply(3)
	select {
	case ok := <-resumed:
		if !ok {
			t.Fatal("worker didn't get a live context after capacity increased")
		}
	case <-ctx.Done():
		t.Fatal("worker didn't resume")
	}
	if strings.Count(updates.String(), "Выделено для устройства 3.") != 2 ||
		!strings.Contains(updates.String(), "Выделено для устройства 1.") {
		t.Fatal("each changed budget must be visible immediately")
	}
}
