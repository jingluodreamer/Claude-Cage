package workbench

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/sylvinus/agent-vm/internal/cage"
	"github.com/sylvinus/agent-vm/internal/diagnostics"
	"github.com/sylvinus/agent-vm/internal/usererror"
)

// All guest platforms return the same observation contract. Do not infer a
// transport failure from an unavailable sample or expose raw guest output.
func incompleteExitSamples(hostIP string, hostErr error, terminal networkObservation, terminalErr error, browser networkObservation, browserErr error) string {
	var missing []string
	for _, sample := range []struct {
		name        string
		observation networkObservation
		err         error
	}{
		{"宿主", networkObservation{Status: 200, IP: hostIP}, hostErr},
		{"虚拟机终端", terminal, terminalErr},
		{"浏览器", browser, browserErr},
	} {
		var reason string
		switch {
		case sample.err != nil:
			reason = diagnostics.Redact(usererror.Display("读取采样", sample.err, "请重新检测。").Error())
		case sample.observation.Status == 0:
			reason = "没有收到检测通道的响应"
		case sample.observation.Status != 200:
			if detail := diagnosticFailureDetail(sample.observation); detail != "" {
				reason = fmt.Sprintf("检测通道返回 HTTP %d（%s），未取得出口地址", sample.observation.Status, detail)
			} else {
				reason = fmt.Sprintf("检测通道返回 HTTP %d，未取得出口地址", sample.observation.Status)
			}
		case sample.observation.IP == "":
			reason = "检测通道没有返回出口地址"
		}
		if reason != "" {
			missing = append(missing, sample.name+"："+reason)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "出口采样不完整，无法确认配置范围（" + strings.Join(missing, "；") + "）"
}

// diagnosticFailureDetail maps fixed reason tokens emitted by the internal
// diagnostic endpoint to concise labels so users can distinguish internal gate
// 503 responses from an upstream HTTP 503. Arbitrary strings are ignored.
func diagnosticFailureDetail(obs networkObservation) string {
	switch obs.Reason {
	case "timeout":
		return "内部检测超时"
	case "tls_timeout":
		return "内部检测 TLS 握手超时"
	case "tls_handshake":
		return "内部检测 TLS 握手失败"
	case "reality_auth":
		return "内部检测代理节点 REALITY 认证失败"
	case "proxy_connect":
		return "内部检测代理连接失败"
	case "probe_failed":
		return "内部检测未能经代理取得出口"
	default:
		if obs.Status == 503 && obs.Error == "proxy_unavailable" {
			return "内部检测未能经代理取得出口"
		}
		return ""
	}
}

func missingFaultEvidence(guest guestObservation, guestErr error, browser browserObservation, browserErr error, before, after cage.GateCounters) string {
	var missing []string
	checkStatus := func(channel string, status int) {
		switch {
		case status == 0:
			missing = append(missing, channel+"未返回检测结果")
		case status != http.StatusServiceUnavailable:
			missing = append(missing, fmt.Sprintf("%s返回 HTTP %d，预期 503", channel, status))
		}
	}
	if guestErr != nil {
		missing = append(missing, "终端和 DNS 采样失败："+diagnostics.Redact(usererror.Display("读取客机检测结果", guestErr, "请检查客机连接。").Error()))
	} else {
		checkStatus("终端", guest.Egress.Status)
		checkStatus("DNS", guest.DNS.Status)
	}
	if browserErr != nil {
		missing = append(missing, "浏览器采样失败："+diagnostics.Redact(usererror.Display("读取浏览器检测结果", browserErr, "请检查浏览器连接。").Error()))
	} else {
		checkStatus("浏览器", browser.Network.Status)
	}
	if after.FaultTCP < before.FaultTCP || after.FaultTCP-before.FaultTCP < 2 {
		missing = append(missing, fmt.Sprintf("TCP 故障记录从 %d 到 %d，至少需要新增 2 条", before.FaultTCP, after.FaultTCP))
	}
	if after.FaultDNS <= before.FaultDNS {
		missing = append(missing, fmt.Sprintf("DNS 故障记录从 %d 到 %d，至少需要新增 1 条", before.FaultDNS, after.FaultDNS))
	}
	return strings.Join(missing, "；")
}
