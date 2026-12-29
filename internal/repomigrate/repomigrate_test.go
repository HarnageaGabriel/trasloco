package repomigrate

import (
	"context"
	"errors"
	"testing"
)

func TestNoneDoesNotMoveContent(t *testing.T) {
	migrator := None{}
	request := Request{
		Source: Repository{Locator: "ado:source"},
		Target: Repository{Locator: "github:target"},
	}

	got, err := migrator.Migrate(context.Background(), request)
	if err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if got.Outcome != OutcomeSkipped {
		t.Errorf("Outcome = %q, want %q", got.Outcome, OutcomeSkipped)
	}
	if got.ContentMoved {
		t.Error("ContentMoved = true, want false")
	}
}

func TestNoneHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	got, err := (None{}).Migrate(ctx, Request{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Migrate() error = %v, want %v", err, context.Canceled)
	}
	if got != (Result{}) {
		t.Fatalf("Migrate() result = %#v, want zero result", got)
	}
}

func TestNoneIsDeterministic(t *testing.T) {
	request := Request{
		Source: Repository{Locator: "source"},
		Target: Repository{Locator: "target"},
	}

	first, err := (None{}).Migrate(context.Background(), request)
	if err != nil {
		t.Fatalf("first Migrate() error = %v", err)
	}
	second, err := (None{}).Migrate(context.Background(), request)
	if err != nil {
		t.Fatalf("second Migrate() error = %v", err)
	}
	if first != second {
		t.Fatalf("results differ: first %#v, second %#v", first, second)
	}
}
