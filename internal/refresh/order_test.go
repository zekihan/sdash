package refresh

import (
	"context"
	"testing"
)

func TestNewerCanceledRequestDoesNotPreventPublication(t *testing.T) {
	var order Order

	first := order.Start()
	second := order.Start()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if order.Accept(ctx, second) || !order.Accept(t.Context(), first) {
		t.Fatal("canceled request superseded an earlier successful refresh")
	}
}
