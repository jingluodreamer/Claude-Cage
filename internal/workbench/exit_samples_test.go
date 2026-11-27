package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sylvinus/agent-vm/internal/cage"
)

func TestIncompleteExitSamplesIdentifyRoutesAndRedactPrivateErrors(t *testing.T) {
	good := networkObservation{Status: 200, IP: "8.8.8.8"}
	message := incompleteExitSamples("", context.DeadlineExceeded, good, nil, networkObservation{}, errors.New("浏览器请求失败 https://user:password@private.example/secret token=private-token /Users/alice/project"))
	for _, want := range []string{"宿主", "超时", "浏览器", "出口采样不完整"} {
		if !strings.Contains(message, want) {
			t.Fatalf("missing diagnostic %q: %s", want, message)
		}
	}
	for _, unwanted := range []string{"虚拟机终端", "private.example", "private-token", "alice", "password"} {
		if strings.Contains(message, unwanted) {
			t.Fatalf("successful route or private data included: %s", message)
		}
	}
	if message := incompleteExitSamples("8.8.8.8", nil, good, nil, good, nil); message != "" {
		t.Fatal("complete samples reported missing", message)
	}
	for _, tc := range []struct {
		observation networkObservation
		want        string
	}{
		{networkObservation{}, "没有收到检测通道的响应"},
		{networkObservation{Status: 503}, "HTTP 503"},
		{networkObservation{Status: 503, Error: "proxy_unavailable"}, "内部检测未能经代理取得出口"},
		{networkObservation{Status: 503, Error: "proxy_unavailable", Reason: "timeout"}, "内部检测超时"},
		{networkObservation{Status: 503, Error: "proxy_unavailable", Reason: "tls_timeout"}, "内部检测 TLS 握手超时"},
		{networkObservation{Status: 503, Error: "proxy_unavailable", Reason: "tls_handshake"}, "内部检测 TLS 握手失败"},
		{networkObservation{Status: 503, Error: "proxy_unavailable", Reason: "reality_auth"}, "内部检测代理节点 REALITY 认证失败"},
		{networkObservation{Status: 503, Error: "proxy_unavailable", Reason: "proxy_connect"}, "内部检测代理连接失败"},
		{networkObservation{Status: 503, Error: "proxy_unavailable", Reason: "probe_failed"}, "内部检测未能经代理取得出口"},
		{networkObservation{Status: 200}, "没有返回出口地址"},
	} {
		message := incompleteExitSamples("8.8.8.8", nil, tc.observation, nil, good, nil)
		if !strings.Contains(message, "虚拟机终端：") || !strings.Contains(message, tc.want) || strings.Contains(message, "宿主：") || strings.Contains(message, "浏览器：") {
			t.Fatalf("wrong route or failure category: %s", message)
		}
	}
	untrusted := incompleteExitSamples("8.8.8.8", nil, networkObservation{Status: 503, Reason: "untrusted https://secret.example"}, nil, good, nil)
	if strings.Contains(untrusted, "secret.example") || strings.Contains(untrusted, "untrusted") || !strings.Contains(untrusted, "检测通道返回 HTTP 503") {
		t.Fatalf("untrusted reason leaked or broke formatting: %s", untrusted)
	}
}

func TestMissingFaultEvidence(t *testing.T) {
	failed := networkObservation{Status: 503}
	guest := guestObservation{Egress: failed, DNS: failed}
	browser := browserObservation{Network: failed}
	before := cage.GateCounters{FaultTCP: 9, FaultDNS: 8}
	after := cage.GateCounters{FaultTCP: 11, FaultDNS: 9}
	for _, tc := range []struct {
		name                 string
		guest                guestObservation
		browser              browserObservation
		guestErr, browserErr error
		before, after        cage.GateCounters
		want                 []string
	}{
		{"complete", guest, browser, nil, nil, before, after, nil},
		{"guest transport", guest, browser, errors.New("客机 SSH 失败 token=secret-value /Users/alice/project"), nil, before, after, []string{"终端和 DNS 采样失败", "SSH"}},
		{"browser transport", guest, browser, nil, context.DeadlineExceeded, before, after, []string{"浏览器采样失败", "超时"}},
		{"unexpected samples", guestObservation{DNS: networkObservation{Status: 200}}, browserObservation{}, nil, nil, before, after, []string{"终端未返回", "DNS返回 HTTP 200", "浏览器未返回"}},
		{"missing denials", guest, browser, nil, nil, before, cage.GateCounters{FaultTCP: 10, FaultDNS: 8}, []string{"TCP 故障记录从 9 到 10", "DNS 故障记录从 8 到 8"}},
		{"counter reset", guest, browser, nil, nil, cage.GateCounters{FaultTCP: ^uint64(0)}, after, []string{"TCP 故障记录"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := missingFaultEvidence(tc.guest, tc.guestErr, tc.browser, tc.browserErr, tc.before, tc.after)
			if (msg == "") != (len(tc.want) == 0) || strings.Contains(msg, "secret-value") || strings.Contains(msg, "alice") {
				t.Fatalf("unexpected fault evidence %q", msg)
			}
			for _, want := range tc.want {
				if !strings.Contains(msg, want) {
					t.Errorf("missing %q in %q", want, msg)
				}
			}
		})
	}
}
