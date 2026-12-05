package session

import (
	"context"
	"testing"
)

func TestInstructions(t *testing.T) {
	ctx := context.Background()
	if got := Instructions(ctx, "Be brief."); got != "Be brief." {
		t.Errorf("none: %q", got)
	}
	ctx = WithInstructions(ctx, "Confirm before booking.")
	if got := Instructions(ctx, ""); got != "Confirm before booking." {
		t.Errorf("scenario only: %q", got)
	}
	if got := Instructions(ctx, "Be brief."); got != "Be brief.\n\nConfirm before booking." {
		t.Errorf("both: %q", got)
	}
}
