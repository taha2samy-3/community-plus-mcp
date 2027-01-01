package tools

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	mcp "github.com/SigNoz/signoz-mcp-server/internal/mcpcontract"
)

const (
	testClusterID  = "0199a7c0-0000-7000-8000-000000000001"
	testPipelineID = "0199a7c0-0000-7000-8000-000000000002"
	testSourceID   = "0199a7c0-0000-7000-8000-000000000003"
)

const savedLogPipelines = `{"status":"success","data":[{"id":"` + testPipelineID + `","signal":"logs","name":"noise","description":"old","enabled":true,
	"allClusters":false,"clusterIds":["` + testClusterID + `"],"filter":"service.name = 'web'","steps":[{"type":"drop","where":"http.route = '/health'"}],"clusters":[],"createdBy":"a"}]}`

var savedSteps = []any{map[string]any{"type": "drop", "where": "http.route = '/health'"}}

func requestBody(t *testing.T, r recordedRequest) map[string]any {
	t.Helper()
	return successJSON(t, r.Body)
}

func assertCode(t *testing.T, res *mcp.CallToolResult, err error, want string) {
	t.Helper()
	if err != nil || !res.IsError || resultCode(t, res) != want {
		t.Fatalf("got err=%v code=%q content=%v, want %s", err, resultCode(t, res), res.Content, want)
	}
}

func assertSuccess(t *testing.T, res *mcp.CallToolResult, err error) map[string]any {
	t.Helper()
	if err != nil || res.IsError {
		t.Fatalf("unexpected error: err=%v content=%v", err, res.Content)
	}
	return successJSON(t, textContent(t, res))
}

func TestCollectorTools_ExplainServersWithoutCollectorSettings(t *testing.T) {
	for name, serve := range map[string]func(http.ResponseWriter, *http.Request){
		"web page":  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<!doctype html><html></html>")) },
		"plain 404": http.NotFound,
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := newAIToolsHandler(t, serve)
			res, err := h.handleListCollectorClusters(testCtx(), makeToolRequest("signoz_list_collector_clusters", nil))
			assertCode(t, res, err, CodeUnsupported)
		})
	}
}

func TestCollectorTools_PropagatePermissionDenied(t *testing.T) {
	h, _ := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(forbiddenBody))
	})
	res, err := h.handleApplyCollectorCluster(testCtx(), makeToolRequest("signoz_apply_collector_cluster", map[string]any{"id": testClusterID}))
	assertCode(t, res, err, CodePermissionDenied)
}

func TestGetCollectorCluster_ReturnsOnlyTheRequestedYAML(t *testing.T) {
	h, _ := newAIToolsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/versions") {
			_, _ = w.Write([]byte(`{"status":"success","data":[{"version":2,"state":"applied","yaml":"two"},{"version":1,"state":"applied","yaml":"one"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"id":"` + testClusterID + `","configState":"applied"}}`))
	})
	call := func(args map[string]any) (*mcp.CallToolResult, error) {
		args["id"] = testClusterID
		return h.handleGetCollectorCluster(testCtx(), makeToolRequest("signoz_get_collector_cluster", args))
	}

	res, err := call(map[string]any{"version": "1"})
	versions := assertSuccess(t, res, err)["versions"].([]any)
	if versions[0].(map[string]any)["yaml"] != nil || versions[1].(map[string]any)["yaml"] != "one" {
		t.Fatalf("got %v, want YAML only on version 1", versions)
	}
	res, err = call(map[string]any{})
	if text := assertSuccess(t, res, err); strings.Contains(textContent(t, res), "yaml") {
		t.Fatalf("history has YAML: %v", text)
	}
	res, err = call(map[string]any{"version": 9})
	assertCode(t, res, err, CodeNotFound)
}

func TestUpdateCollectorCluster_KeepsOmittedFields(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"id":"` + testClusterID + `","name":"prod","dataEndpoint":"https://a:4318","labels":{"env":"prod"},"state":"connected"}}`))
	})
	res, err := h.handleUpdateCollectorCluster(testCtx(), makeToolRequest("signoz_update_collector_cluster", map[string]any{"id": testClusterID, "name": "prod-eu"}))
	assertSuccess(t, res, err)
	want := map[string]any{"name": "prod-eu", "dataEndpoint": "https://a:4318", "labels": map[string]any{"env": "prod"}}
	if got := requests()[1]; got.Method != http.MethodPut || !reflect.DeepEqual(requestBody(t, got), want) {
		t.Fatalf("got %s %s, want PUT %v", got.Method, got.Body, want)
	}
}

func TestApplyCollectorCluster_SendsTheVersionToRestoreOnce(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	res, err := h.handleApplyCollectorCluster(testCtx(), makeToolRequest("signoz_apply_collector_cluster", map[string]any{"id": testClusterID, "version": 3}))
	assertCode(t, res, err, CodeUpstreamError)
	got := requests()
	if len(got) != 1 || got[0].Path != "/api/v1/collectors/clusters/"+testClusterID+"/versions" || got[0].Body != `{"version":3}` {
		t.Fatalf("unexpected requests %+v", got)
	}
}

func TestApplyCollectorCluster_AppliesOnlyTheReviewedRevision(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"version":4,"state":"pending"}}`))
	})
	apply := func(args map[string]any) (*mcp.CallToolResult, error) {
		args["id"], args["revision"] = testClusterID, "abc"
		return h.handleApplyCollectorCluster(testCtx(), makeToolRequest("signoz_apply_collector_cluster", args))
	}
	res, err := apply(map[string]any{})
	assertSuccess(t, res, err)
	if got := requests(); len(got) != 1 || got[0].Path != "/api/v1/collectors/clusters/"+testClusterID+"/apply" {
		t.Fatalf("unexpected requests %+v", got)
	}
	res, err = apply(map[string]any{"version": 3})
	assertCode(t, res, err, CodeValidationFailed)
}

func TestUpdateCollectorSource_MergesSpec(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"id":"` + testSourceID + `","name":"redis","enabled":false,"clusterIds":["` + testClusterID + `"],"yaml":"y",
			"spec":{"targets":["redis:9121"],"scrapeInterval":"30s","scrapeTimeout":"5s"}}}`))
	})
	call := func(spec any) (*mcp.CallToolResult, error) {
		return h.handleUpdateCollectorSource(testCtx(), makeToolRequest("signoz_update_collector_source", map[string]any{"id": testSourceID, "spec": spec}))
	}
	res, err := call(map[string]any{"scrapeInterval": "15s", "scrapeTimeout": nil})
	assertSuccess(t, res, err)
	want := map[string]any{
		"name": "redis", "enabled": false, "clusterIds": []any{testClusterID},
		"spec": map[string]any{"targets": []any{"redis:9121"}, "scrapeInterval": "15s"},
	}
	if got := requestBody(t, requests()[1]); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	res, err = call(map[string]any{"interval": "15s"})
	assertCode(t, res, err, CodeValidationFailed)
}

func TestCreateCollectorSource_ChecksTheFieldsOfItsKind(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"id":"` + testSourceID + `"}}`))
	})
	call := func(args map[string]any) (*mcp.CallToolResult, error) {
		args["name"] = "app"
		return h.handleCreateCollectorSource(testCtx(), makeToolRequest("signoz_create_collector_source", args))
	}
	for name, args := range map[string]map[string]any{
		"no kind":                 {"spec": map[string]any{"targets": []any{"a:1"}}},
		"unknown kind":            {"kind": "oracle"},
		"other kind's field":      {"kind": "log_files", "spec": map[string]any{"targets": []any{"a:1"}}},
		"settings where are none": {"kind": "kubernetes_events", "spec": map[string]any{"namespaces": []any{"a"}}},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := call(args)
			assertCode(t, res, err, CodeValidationFailed)
		})
	}
	if len(requests()) != 0 {
		t.Fatalf("invalid sources reached SigNoz: %+v", requests())
	}

	res, err := call(map[string]any{"kind": "log_files", "clusterIds": []any{testClusterID}, "spec": map[string]any{"paths": []any{"/var/log/app/*.log"}}})
	assertSuccess(t, res, err)
	want := map[string]any{"name": "app", "kind": "log_files", "clusterIds": []any{testClusterID}, "spec": map[string]any{"paths": []any{"/var/log/app/*.log"}}}
	if got := requestBody(t, requests()[0]); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestGetCollectorSource_UsesTelemetryWithoutAScrapeStatus(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/telemetry") {
			_, _ = w.Write([]byte(`{"status":"success","data":{"window":"1h","sources":[{"sourceId":"` + testSourceID + `","received":5},{"sourceId":"other","received":9}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"id":"` + testSourceID + `","kind":"log_files","name":"app","spec":{}}}`))
	})
	call := func(args map[string]any) (*mcp.CallToolResult, error) {
		args["id"] = testSourceID
		return h.handleGetCollectorSource(testCtx(), makeToolRequest("signoz_get_collector_source", args))
	}
	res, err := call(map[string]any{"timeRange": "1h"})
	rows := assertSuccess(t, res, err)["telemetry"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["received"] != float64(5) {
		t.Fatalf("got %v, want only the rows of the source", rows)
	}
	if got := requests()[1]; got.Path != "/api/v1/collectors/telemetry" {
		t.Fatalf("unexpected request %+v", got)
	}
	res, err = call(map[string]any{"cluster": "prod"})
	assertCode(t, res, err, CodeValidationFailed)
}

func TestGetCollectorChanges_LeavesTheGeneratedSettingsOut(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"fromVersion":2,"toVersion":0,"changes":[{"kind":"source","action":"added","name":"app"}],"rounds":[1,5],"fromYaml":"a","toYaml":"b"}}`))
	})
	res, err := h.handleGetCollectorChanges(testCtx(), makeToolRequest("signoz_get_collector_changes", map[string]any{"id": testClusterID}))
	out := assertSuccess(t, res, err)
	if len(out["changes"].([]any)) != 1 || out["fromYaml"] != nil || out["toYaml"] != nil {
		t.Fatalf("unexpected changes %v", out)
	}
	if got := requests()[0]; got.Method != http.MethodGet || got.Path != "/api/v1/collectors/clusters/"+testClusterID+"/changes" {
		t.Fatalf("unexpected request %+v", got)
	}
}

func TestGetCollectorTelemetry_ReportsAQueryThatFailed(t *testing.T) {
	h, _ := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"signals":[],"error":"timeout"}}`))
	})
	res, err := h.handleGetCollectorTelemetry(testCtx(), makeToolRequest("signoz_get_collector_telemetry", map[string]any{"clusterId": testClusterID}))
	assertCode(t, res, err, CodeUpstreamError)
}

func TestGetCollectorInstallCommand(t *testing.T) {
	h, _ := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	call := func(args map[string]any) (*mcp.CallToolResult, error) {
		return h.handleGetCollectorInstallCommand(testCtx(), makeToolRequest("signoz_get_collector_install_command", args))
	}
	for platform, want := range map[string]string{
		"kubernetes": "curl -fsSL -H 'Authorization: Bearer CLUSTER_TOKEN' 'https://signoz.example.com/api/v1/collectors/opamp/install?platform=kubernetes&url=https%3A%2F%2Fsignoz.example.com' | kubectl apply -f -",
		"linux":      "curl -fsSL -H 'Authorization: Bearer CLUSTER_TOKEN' 'https://signoz.example.com/api/v1/collectors/opamp/install?access=machine&platform=linux&role=machine&url=https%3A%2F%2Fsignoz.example.com' | sudo sh",
	} {
		res, err := call(map[string]any{"platform": platform, "signozUrl": "https://signoz.example.com/", "onlyThisMachine": true})
		if got := assertSuccess(t, res, err)["command"]; got != want {
			t.Fatalf("got %v\nwant %s", got, want)
		}
	}
	for name, address := range map[string]string{
		"shell":  "https://signoz.example.com/';reboot;'",
		"login":  "https://user:pass@signoz.example.com",
		"scheme": "ftp://signoz.example.com",
	} {
		t.Run(name, func(t *testing.T) {
			res, err := call(map[string]any{"platform": "linux", "signozUrl": address})
			assertCode(t, res, err, CodeValidationFailed)
		})
	}
}

func TestCollectorPipelines_RejectStepsThatSigNozWouldMisread(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	for name, test := range map[string]struct {
		signal string
		step   map[string]any
	}{
		"misspelled condition":   {"logs", map[string]any{"type": "drop", "Where": "a = 'b'"}},
		"old rule":               {"logs", map[string]any{"type": "drop_log", "service": "web"}},
		"other signal":           {"logs", map[string]any{"type": "rename_metric", "fields": []any{map[string]any{"from": "a", "to": "b"}}}},
		"other step's field":     {"logs", map[string]any{"type": "drop", "pattern": "GET /health"}},
		"condition on a sample":  {"logs", map[string]any{"type": "sample", "where": "a = 'b'", "percent": 10}},
		"trace limit on logs":    {"logs", map[string]any{"type": "sample", "percent": 10, "maxSpansPerSecond": 5}},
		"combine on logs":        {"logs", map[string]any{"type": "remove", "combine": "sum"}},
		"misspelled row":         {"traces", map[string]any{"type": "set", "fields": []any{map[string]any{"field": "a", "value": "b"}}}},
		"value in a rename":      {"traces", map[string]any{"type": "rename", "fields": []any{map[string]any{"from": "a", "value": "b"}}}},
		"sample rule without %":  {"traces", map[string]any{"type": "sample", "rules": []any{map[string]any{"where": "a = 'b'"}}}},
		"row that is not object": {"traces", map[string]any{"type": "remove", "fields": []any{"a"}}},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := h.handleCreateCollectorPipeline(testCtx(), makeToolRequest("signoz_create_collector_pipeline", map[string]any{
				"signal": test.signal, "name": "noise", "allClusters": true, "steps": []any{test.step},
			}))
			assertCode(t, res, err, CodeValidationFailed)
		})
	}
	if len(requests()) != 0 {
		t.Fatalf("invalid steps reached SigNoz: %+v", requests())
	}
}

func TestCreateCollectorPipeline_NeedsAnExplicitClusterChoice(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"status":"success","data":{"id":"` + testPipelineID + `"}}`))
	})
	call := func(extra map[string]any) (*mcp.CallToolResult, error) {
		args := map[string]any{"signal": "metrics", "name": "cheap", "filter": "metric_name LIKE 'go_%'", "steps": `[{"type":"drop"}]`}
		for key, value := range extra {
			args[key] = value
		}
		return h.handleCreateCollectorPipeline(testCtx(), makeToolRequest("signoz_create_collector_pipeline", args))
	}
	res, err := call(nil)
	assertCode(t, res, err, CodeValidationFailed)
	res, err = call(map[string]any{"allClusters": false})
	assertCode(t, res, err, CodeValidationFailed)
	res, err = call(map[string]any{"allClusters": false, "clusterIds": []any{}})
	assertCode(t, res, err, CodeValidationFailed)
	res, err = call(map[string]any{"allClusters": "true", "clusterIds": []any{testClusterID}})
	assertCode(t, res, err, CodeValidationFailed)

	res, err = call(map[string]any{"clusterIds": []any{testClusterID}})
	if out := assertSuccess(t, res, err); !strings.Contains(out["notes"].([]any)[0].(string), "signoz_apply_collector_cluster") {
		t.Fatalf("result does not say that an apply is needed: %v", out)
	}
	want := map[string]any{
		"signal": "metrics", "name": "cheap", "enabled": true, "allClusters": false, "clusterIds": []any{testClusterID},
		"filter": "metric_name LIKE 'go_%'", "steps": []any{map[string]any{"type": "drop"}},
	}
	if got := requestBody(t, requests()[0]); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestUpdateCollectorPipeline(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(savedLogPipelines)) })
	call := func(args map[string]any) (*mcp.CallToolResult, error) {
		args["id"] = testPipelineID
		return h.handleUpdateCollectorPipeline(testCtx(), makeToolRequest("signoz_update_collector_pipeline", args))
	}

	res, err := call(map[string]any{"enabled": false})
	assertSuccess(t, res, err)
	if got := requests(); len(got) != 1 || got[0].Method != http.MethodPatch || got[0].Body != `{"enabled":false}` {
		t.Fatalf("turning a pipeline off must change nothing else, got %+v", got)
	}

	res, err = call(map[string]any{"description": "new", "signal": "logs"})
	assertSuccess(t, res, err)
	want := map[string]any{
		"name": "noise", "description": "new", "enabled": true, "allClusters": false, "clusterIds": []any{testClusterID},
		"filter": "service.name = 'web'", "steps": savedSteps,
	}
	if got := requests()[2]; got.Method != http.MethodPut || !reflect.DeepEqual(requestBody(t, got), want) {
		t.Fatalf("got %s %s, want PUT %v", got.Method, got.Body, want)
	}

	res, err = call(map[string]any{"description": "new"})
	assertCode(t, res, err, CodeValidationFailed)
}

func TestPreviewCollectorPipeline(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(savedLogPipelines))
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"unit":"logs","total":2,"arrived":2,"stored":1,"steps":[],"samples":[],"generatedYaml":"y","notes":["older"]}}`))
	})
	call := func(args map[string]any) (*mcp.CallToolResult, error) {
		return h.handlePreviewCollectorPipeline(testCtx(), makeToolRequest("signoz_preview_collector_pipeline", args))
	}

	res, err := call(map[string]any{"signal": "logs", "id": testPipelineID, "timeRange": "1h"})
	out := assertSuccess(t, res, err)
	if out["stored"] != float64(1) || out["generatedYaml"] != nil || !reflect.DeepEqual(out["notes"], []any{"older"}) {
		t.Fatalf("unexpected preview %v", out)
	}
	want := map[string]any{
		"window": "1h", "limit": float64(10), "clusterIds": []any{testClusterID},
		"pipeline": map[string]any{"id": testPipelineID, "name": "noise"},
		"filter":   "service.name = 'web'", "steps": savedSteps,
	}
	if got := requests()[1]; got.Path != "/api/v1/collectors/preview/logs" || !reflect.DeepEqual(requestBody(t, got), want) {
		t.Fatalf("got %s %s, want %v", got.Path, got.Body, want)
	}

	res, err = call(map[string]any{"signal": "logs", "id": testPipelineID, "filter": "", "sampleFilter": "level = 'x'", "steps": []any{map[string]any{"type": "parse", "format": "json"}}})
	assertSuccess(t, res, err)
	got := requestBody(t, requests()[3])
	if got["filter"] != "" || got["search"] != "level = 'x'" || !reflect.DeepEqual(got["steps"], []any{map[string]any{"type": "parse", "format": "json"}}) {
		t.Fatalf("draft does not replace what is saved: %v", got)
	}

	for name, args := range map[string]map[string]any{
		"nothing to test":   {"signal": "logs"},
		"only a new filter": {"signal": "logs", "filter": "a = 'b'"},
		"unknown window":    {"signal": "logs", "id": testPipelineID, "timeRange": "2d"},
		"large limit":       {"signal": "logs", "id": testPipelineID, "limit": 51},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := call(args)
			assertCode(t, res, err, CodeValidationFailed)
		})
	}
}

func TestReorderCollectorPipelines_AcceptsNoContent(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	res, err := h.handleReorderCollectorPipelines(testCtx(), makeToolRequest("signoz_reorder_collector_pipelines", map[string]any{"signal": "traces", "ids": []any{testPipelineID}}))
	assertSuccess(t, res, err)
	if got := requests()[0]; got.Method != http.MethodPut || got.Path != "/api/v1/collectors/pipelines/order" {
		t.Fatalf("unexpected request %+v", got)
	}
}

func TestExportCollectorSettings_RejectsAMalformedSignal(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	res, err := h.handleExportCollectorSettings(testCtx(), makeToolRequest("signoz_export_collector_settings", map[string]any{"signal": 5}))
	assertCode(t, res, err, CodeValidationFailed)
	if len(requests()) != 0 {
		t.Fatalf("malformed signal exported everything: %+v", requests())
	}
}

func TestImportCollectorSettings_SavesOnlyAfterADryRun(t *testing.T) {
	h, requests := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"saved":false,"changes":[],"revision":"r1"}}`))
	})
	call := func(args map[string]any) (*mcp.CallToolResult, error) {
		args["yaml"] = "version: 1"
		return h.handleImportCollectorSettings(testCtx(), makeToolRequest("signoz_import_collector_settings", args))
	}
	res, err := call(map[string]any{})
	assertSuccess(t, res, err)
	if got := requestBody(t, requests()[0]); got["dryRun"] != true {
		t.Fatalf("import must be a dry run by default, got %v", got)
	}
	res, err = call(map[string]any{"dryRun": false})
	assertCode(t, res, err, CodeValidationFailed)
	res, err = call(map[string]any{"dryRun": "false", "revision": "r1"})
	assertSuccess(t, res, err)
	if got := requestBody(t, requests()[1]); got["dryRun"] != false || got["revision"] != "r1" {
		t.Fatalf("unexpected body %v", got)
	}
}

func TestCreateCollectorSecret_NeverEchoesTheValue(t *testing.T) {
	h, _ := newAIToolsHandler(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"name":"redis","hasValue":true}}`))
	})
	call := func(kind, value string) (*mcp.CallToolResult, error) {
		return h.handleCreateCollectorSecret(testCtx(), makeToolRequest("signoz_create_collector_secret", map[string]any{"name": "redis", "kind": kind, "fileName": "redis", "value": value}))
	}
	res, err := call("ui", "hunter2")
	assertSuccess(t, res, err)
	if strings.Contains(textContent(t, res), "hunter2") {
		t.Fatal("result has the secret value")
	}
	res, err = call("k8s", "hunter2")
	assertCode(t, res, err, CodeValidationFailed)
	res, err = call("ui", "")
	assertCode(t, res, err, CodeValidationFailed)
}
