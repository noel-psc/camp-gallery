//go:build production

package main

import (
	"testing"
	"time"
)

func TestRenewalDecision(t *testing.T) {
	now := time.Now()
	ready := state{ID: 1, RenewAt: now.Add(time.Hour)}
	waiting := ready
	waiting.Submitted = now.Add(-5 * time.Minute)
	for _, tc := range []struct {
		s             state
		matched, auto bool
		want          string
	}{
		{state{}, false, false, "issue"}, {ready, false, false, "manual-bind"}, {ready, true, false, "verified"}, {ready, false, true, "deploy"}, {waiting, false, true, "pending"}, {waiting, true, true, "verified"}, {state{Attempt: now}, false, false, "cooldown"}, {state{ID: 1, RenewAt: now}, true, true, "issue"},
	} {
		if got := tc.s.decision(now, tc.matched, tc.auto); got != tc.want {
			t.Errorf("got %s want %s", got, tc.want)
		}
	}
}
func TestProductionRequiresConsent(t *testing.T) {
	t.Setenv("CERT_MODE", "bootstrap")
	t.Setenv("ACME_ACCEPT_TERMS", "")
	if _, err := renew(t.Context(), nil); err == nil || err.Error() != "未设置签发模式或未同意正式条款" {
		t.Fatal(err)
	}
}
