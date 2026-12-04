package space

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestLocalStepContext pins the rule CloneOrFetch's local step runs under
// (fb-20261204-1f37b6): a caller's DEADLINE does not stop it (the fetch spent
// that budget), a caller's CANCELLATION does, and the step is always bounded
// when the caller was.
func TestLocalStepContext(t *testing.T) {
	t.Parallel()
	const floor = 200 * time.Millisecond

	t.Run("an expired deadline gives the step the floor", func(t *testing.T) {
		t.Parallel()
		parent, cancelParent := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancelParent()
		before := time.Now()
		ctx, stop := localStepContext(parent, floor)
		defer stop()
		if err := ctx.Err(); err != nil {
			t.Fatalf("step context already ended (%v) because the caller's deadline passed", err)
		}
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("step context has no deadline although the caller had one: a read verb could hang")
		}
		if deadline.Before(before.Add(floor)) {
			t.Fatalf("step deadline %s is less than the %s floor", deadline.Sub(before), floor)
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Fatal("step context never ended: the floor does not bound it")
		}
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("step ended with %v, want its own deadline", ctx.Err())
		}
	})

	t.Run("a later caller deadline is kept", func(t *testing.T) {
		t.Parallel()
		want := time.Now().Add(time.Hour)
		parent, cancelParent := context.WithDeadline(context.Background(), want)
		defer cancelParent()
		ctx, stop := localStepContext(parent, floor)
		defer stop()
		if got, ok := ctx.Deadline(); !ok || !got.Equal(want) {
			t.Fatalf("step deadline = %v (%v), want the caller's %v", got, ok, want)
		}
	})

	t.Run("a caller with no deadline imposes none", func(t *testing.T) {
		t.Parallel()
		ctx, stop := localStepContext(context.Background(), floor)
		defer stop()
		if got, ok := ctx.Deadline(); ok {
			t.Fatalf("step deadline = %v, want none: an interactive sync must not gain a cap", got)
		}
	})

	t.Run("cancellation stops the step", func(t *testing.T) {
		t.Parallel()
		ancestor, cancelAncestor := context.WithCancel(context.Background())
		parent, cancelParent := context.WithTimeout(ancestor, time.Hour)
		defer cancelParent()
		ctx, stop := localStepContext(parent, floor)
		defer stop()
		cancelAncestor()
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Fatal("step context ignored the caller's cancellation")
		}
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatalf("step ended with %v, want context.Canceled", ctx.Err())
		}
	})
}
