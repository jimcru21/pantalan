package sshprotection

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestLostFail2BanTicketDoesNotVerifyRemovalUntilNFTElementIsGone(t *testing.T) {
	ip := netip.MustParseAddr("192.0.2.1")
	present, canRemove := true, false
	run := func(_ context.Context, _ string, args ...string) (string, error) {
		if args[0] == "delete" {
			if canRemove {
				present = false
			}
			return "", nil
		}
		if present {
			return `{"nftables":[{"set":{"name":"v4","elem":["192.0.2.1"]}}]}`, nil
		}
		return `{"nftables":[{"set":{"name":"v4","elem":[]}}]}`, nil
	}
	if err := removeStaleBan(t.Context(), ip, run); !errors.Is(err, errSSHBanStillEnforced) {
		t.Fatalf("the kernel still blocks the address: got %v, want the removal unverified", err)
	}
	canRemove = true
	if err := removeStaleBan(t.Context(), ip, run); err != nil || present {
		t.Fatalf("retry did not verify removal of the kernel block: %v, present=%t", err, present)
	}
}

func TestSharedRulesUseRemainingTimeAfterLookup(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	active := map[string]time.Time{
		"192.0.2.1":   now.Add(time.Second),
		"2001:db8::1": now.Add(3 * time.Second),
	}
	list := func(_ context.Context, args ...string) (string, error) {
		if args[0] == "list" {
			return "table inet " + sharedTable, nil
		}
		now = now.Add(2 * time.Second)
		return sharedOwner, nil
	}
	var submitted string
	submit := func(_ context.Context, batch *strings.Builder) error {
		submitted = batch.String()
		return nil
	}
	if err := reconcileSharedRules(t.Context(), nil, active, func() time.Time { return now }, list, submit); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(submitted, "192.0.2.1") || !strings.Contains(submitted, "2001:db8::1 timeout 1000ms") {
		t.Fatalf("submission at T+2s did not omit T+1s expiry and give the other ban 1s: %s", submitted)
	}
	if _, ok := active["192.0.2.1"]; ok {
		t.Fatal("an omitted expired entry would still be reported as enforced")
	}
}
