package sip

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestFirstResponseDeadlineAllowsProvisional(t *testing.T) {
	tx := &Transaction{resp: make(chan *Response, 1)}
	tx.SetFirstResponseTimeout(15 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := tx.GetResponseContext(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("missing first-response deadline: %v", err)
	}
	tx.resp <- NewResponse("", DefaultSipVersion, 100, "Trying", nil, nil)
	ctx2, cancel2 := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel2()
	if _, err := tx.GetResponseContext(ctx2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("provisional did not release deadline: %v", err)
	}
}
