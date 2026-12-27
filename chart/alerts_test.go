package chart

import (
	"strings"
	"testing"
)

const prometheusImage = "quay.io/prometheus/prometheus:v3.17.0-distroless" // the one the monitoring chart runs

func TestAlerts(t *testing.T) {
	rule := render(t)["PrometheusRule"]
	rules := at(t, rule, "spec", "groups", 0, "rules").([]any)
	if len(rules) != 2 {
		t.Fatalf("got %d alerts", len(rules))
	}
	for i, tc := range []struct{ name, limit, wait, severity string }{
		{"ServiceFailing", "> 0.05", "1m", "warning"},
		{"ServiceDown", "== 0", "2m", "critical"},
	} {
		r := rules[i]
		want(t, tc.name, at(t, r, "alert"))
		want(t, tc.wait, at(t, r, "for"))
		want(t, "demo-shop", at(t, r, "labels", "service"))
		want(t, tc.severity, at(t, r, "labels", "severity"))
		if expr := at(t, r, "expr").(string); !strings.Contains(expr, `"demo-shop"`) || !strings.Contains(expr, tc.limit) {
			t.Errorf("%s: %s", tc.name, expr)
		}
		if summary := at(t, r, "annotations", "summary").(string); !strings.HasPrefix(summary, "demo-shop") {
			t.Errorf("%s: %s", tc.name, summary)
		}
	}
}

// Prometheus' own test program feeds the rules with made-up numbers. A series
// like 0+6x20 starts at 0 and rises by 6 every minute, 20 times.
const ruleTests = `
rule_files: [rules.yaml]
evaluation_interval: 30s
tests:
  - name: 10% of plenty of requests fail
    interval: 1m
    input_series:
      - {series: 'http_requests_total{service="demo-shop",status="200"}', values: "0+54x20"}
      - {series: 'http_requests_total{service="demo-shop",status="500"}', values: "0+6x20"}
      - {series: 'http_requests_total{service="other",status="200"}', values: "0+9000x20"}
    alert_rule_test:
      - eval_time: 10m
        alertname: ServiceFailing
        exp_alerts:
          - exp_labels: {service: demo-shop, severity: warning}
            exp_annotations: {summary: "demo-shop: 10% of requests failed in the last 5 minutes"}
  - name: 1% fail
    interval: 1m
    input_series:
      - {series: 'http_requests_total{service="demo-shop",status="200"}', values: "0+99x20"}
      - {series: 'http_requests_total{service="demo-shop",status="500"}', values: "0+1x20"}
    alert_rule_test:
      - {eval_time: 10m, alertname: ServiceFailing, exp_alerts: []}
  - name: everything fails, but almost nobody asks
    interval: 1m
    input_series:
      - {series: 'http_requests_total{service="demo-shop",status="500"}', values: "0+1x20"}
    alert_rule_test:
      - {eval_time: 10m, alertname: ServiceFailing, exp_alerts: []}
  - name: only the new version fails, which Discord hears about once, when it is undone
    interval: 1m
    input_series:
      - {series: 'http_requests_total{service="demo-shop",role="canary",status="500"}', values: "0+60x20"}
      - {series: 'http_requests_total{service="demo-shop",role="stable",status="200"}', values: "0+60x20"}
    alert_rule_test:
      - {eval_time: 10m, alertname: ServiceFailing, exp_alerts: []}
  - name: another service fails
    interval: 1m
    input_series:
      - {series: 'http_requests_total{service="other",status="500"}', values: "0+60x20"}
      - {series: 'rollout_info_replicas_available{name="other"}', values: "0x20"}
    alert_rule_test:
      - {eval_time: 10m, alertname: ServiceFailing, exp_alerts: []}
      - {eval_time: 10m, alertname: ServiceDown, exp_alerts: []}
  - name: no copy runs
    interval: 30s
    input_series:
      - {series: 'rollout_info_replicas_available{name="demo-shop"}', values: "2x4 0x20"}
    alert_rule_test:
      - {eval_time: 3m30s, alertname: ServiceDown, exp_alerts: []}
      - eval_time: 6m
        alertname: ServiceDown
        exp_alerts:
          - exp_labels: {service: demo-shop, severity: critical}
            exp_annotations: {summary: "demo-shop is down: no copy of it is running"}
`

func TestAlertRules(t *testing.T) {
	promtool(t, at(t, render(t)["PrometheusRule"], "spec"), ruleTests)
}
