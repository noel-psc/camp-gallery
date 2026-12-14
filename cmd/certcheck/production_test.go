//go:build production

package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	cas "github.com/alibabacloud-go/cas-20200407/v2/client"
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
func TestNotifyUntilBothBound(t *testing.T) {
	now := time.Now()
	s := state{ID: 123, RenewAt: now.Add(time.Hour)}
	if _, err := s.report("notify", s.decision(now, false, false)); err == nil || !strings.Contains(err.Error(), "123") {
		t.Fatal("未绑定时应触发告警并指明证书")
	}
	if msg, err := s.report("notify", s.decision(now, true, false)); err != nil || !strings.HasPrefix(msg, "verified ") {
		t.Fatal(msg, err)
	}
}

func TestStartDeployment(t *testing.T) {
	for _, tc := range []struct {
		response *cas.UpdateDeploymentJobStatusResponse
		err      error
	}{
		{nil, errors.New("denied")}, {nil, nil}, {&cas.UpdateDeploymentJobStatusResponse{}, nil},
		{&cas.UpdateDeploymentJobStatusResponse{Body: &cas.UpdateDeploymentJobStatusResponseBody{RequestId: new("accepted")}}, nil},
	} {
		err := startDeployment(42, func(r *cas.UpdateDeploymentJobStatusRequest) (*cas.UpdateDeploymentJobStatusResponse, error) {
			if *r.JobId != 42 || *r.Status != "pending" {
				t.Fatal(r)
			}
			return tc.response, tc.err
		})
		if (err == nil) != (tc.response != nil && tc.response.Body != nil) {
			t.Fatalf("错误的启动结果：%v", err)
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
