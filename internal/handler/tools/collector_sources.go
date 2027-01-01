package tools

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/SigNoz/signoz-mcp-server/internal/client"
	mcp "github.com/SigNoz/signoz-mcp-server/internal/mcpcontract"
)

const collectorSourceIDDescription = "Source UUID from signoz_list_collector_sources."

var (
	collectorWindows = []string{"15m", "1h", "6h"}
	pollFields       = []string{"scrapeInterval"}
	addressFields    = []string{"targets", "scrapeInterval"}
	databaseFields   = []string{"targets", "scrapeInterval", "username", "secretName", "tls"}
	webLoginFields   = []string{"targets", "scrapeInterval", "username", "secretName"}

	// collectorSourceKinds has the spec fields that SigNoz reads for each kind. It drops the others.
	collectorSourceKinds = map[string][]string{
		"prometheus": {
			"targets", "metricsPath", "scheme", "scrapeInterval", "scrapeTimeout", "authKind", "secretName",
			"username", "clientId", "tokenUrl", "caFile", "certFile", "keyFile", "labels",
		},
		"http_check":                 addressFields,
		"host_metrics":               pollFields,
		"log_files":                  {"paths", "excludePaths", "lineStart", "fromStart"},
		"windows_events":             {"channels"},
		"kubernetes_logs":            {"namespaces", "excludeNamespaces"},
		"kubernetes_metrics":         pollFields,
		"kubernetes_events":          {},
		"kubernetes_cluster_metrics": pollFields,
		"postgresql":                 databaseFields,
		"mysql":                      databaseFields,
		"mongodb":                    databaseFields,
		"redis":                      databaseFields,
		"memcached":                  addressFields,
		"rabbitmq":                   webLoginFields,
		"elasticsearch":              webLoginFields,
		"nginx":                      addressFields,
		"apache":                     addressFields,
	}
)

func collectorWindowField() mcp.ToolOption {
	return mcp.WithString("timeRange", mcp.Enum(collectorWindows...), mcp.DefaultString("15m"), mcp.Description("How far back to read, ending now: 15m, 1h or 6h. Defaults to 15m."))
}

func collectorWindowArg(args map[string]any) (string, *mcp.CallToolResult) {
	window, failure := optionalStringArg(args, "timeRange")
	if failure != nil {
		return "", failure
	}
	if window != "" && !slices.Contains(collectorWindows, window) {
		return "", validationError("timeRange", "use 15m, 1h or 6h")
	}
	return window, nil
}

func (h *Handler) RegisterCollectorSourceHandlers(s *mcp.Server) {
	search := mcp.WithString("searchContext", mcp.Description(searchContextParamDescription))
	id := mcp.WithString("id", mcp.Required(), mcp.Description(collectorSourceIDDescription))
	enabled := mcp.WithString("enabled", boolOrStringType(), mcp.Description("Whether collectors read the source. New sources are enabled by default."))
	clusterIDs := mcp.WithArray("clusterIds", mcp.WithStringItems(), mcp.Description("UUIDs of the clusters whose collectors read the source. On update this replaces the whole list."))
	spec := func(opts ...mcp.PropertyOption) mcp.ToolOption {
		return mcp.WithObject("spec", append(opts, openObject(), mcp.Description(
			`Settings of the source. Example for prometheus: {"targets":["node-exporter:9100"],"metricsPath":"/metrics","scrapeInterval":"30s"}. Fields by kind. `+
				"prometheus: targets (host:port), metricsPath, scheme, scrapeInterval, scrapeTimeout, labels, authKind: none, bearer (secretName), basic (username, secretName), oauth2 (clientId, secretName, tokenUrl) or mtls (certFile, keyFile, caFile). "+
				"postgresql, mysql, mongodb, redis: targets (host:port), username, secretName, tls. rabbitmq, elasticsearch: targets (URLs), username, secretName. memcached: targets (host:port). http_check, nginx, apache: targets (URLs). "+
				"log_files: paths, excludePaths, lineStart (regex that starts a multi-line log), fromStart. windows_events: channels. kubernetes_logs: namespaces, excludeNamespaces. All metric kinds: scrapeInterval. "+
				"Name secrets from signoz_list_collector_secrets and never put a secret value here. On update, omitted fields keep their value and null removes one."))...)
	}

	h.addTool(s, mcp.NewTool("signoz_list_collector_sources", "List collector sources",
		withReadOnlyToolAnnotations(), search,
		mcp.WithDescription("List what managed collectors read besides the OTLP data of apps: Prometheus endpoints, log files, machines, Kubernetes, databases and web servers, with settings and clusters. To see whether a source delivers data, use signoz_get_collector_source. Needs SigNoz Community Plus."),
	), h.handleListCollectorSources)
	h.addTool(s, mcp.NewTool("signoz_get_collector_source", "Check a collector source",
		withReadOnlyToolAnnotations(), search, id, collectorWindowField(),
		mcp.WithString("cluster", mcp.Description("prometheus only: only check the collectors of the cluster with this name.")),
		mcp.WithDescription("Read one source and whether it delivers data. For prometheus, status shows which targets are up, scrape duration and recent values from stored metrics. For other kinds, telemetry shows how much collectors received and how many values they could not read. Use it to find out why a source sends nothing."),
	), h.handleGetCollectorSource)
	h.addTool(s, mcp.NewTool("signoz_create_collector_source", "Create a collector source",
		withCreateToolAnnotations(), search, enabled, clusterIDs, spec(),
		mcp.WithString("name", mcp.Required(), mcp.Description("Unique source name. For prometheus it becomes the job label of the metrics.")),
		mcp.WithString("kind", mcp.Required(), mcp.Enum(slices.Sorted(maps.Keys(collectorSourceKinds))...), mcp.Description("What to read. It cannot change later. kubernetes_* and host_metrics read where collectors run, and kinds with targets read over the network.")),
		mcp.WithDescription("Add something for the collectors of one or more clusters to read. In a cluster, one collector reads each target, so nothing is stored twice. SigNoz validates and saves the source. Reading starts after signoz_apply_collector_cluster."),
	), h.handleCreateCollectorSource)
	h.addTool(s, mcp.NewTool("signoz_update_collector_source", "Update a collector source",
		withUpdateToolAnnotations(), search, id, enabled, clusterIDs, spec(),
		mcp.WithString("name", mcp.Description("New source name. For prometheus it changes the job label of new metrics.")),
		mcp.WithDescription("Change a source. Omitted fields keep their value, and its kind stays. Collectors get the change after signoz_apply_collector_cluster."),
	), h.handleUpdateCollectorSource)
	h.addTool(s, mcp.NewTool("signoz_delete_collector_source", "Delete a collector source",
		withDeleteToolAnnotations(), search, id,
		mcp.WithDescription("Permanently delete a source. Collectors stop reading it after signoz_apply_collector_cluster. Stored data stays. To pause a source, set enabled to false with signoz_update_collector_source."),
	), h.handleDeleteCollectorSource)
}

func (h *Handler) handleListCollectorSources(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	raw, err := upstream.ListCollectorSources(ctx)
	if err != nil {
		return collectorError(err), nil
	}
	sources, failure := decodeCollectorData[[]map[string]any](raw)
	if failure != nil {
		return failure, nil
	}
	for _, source := range sources {
		delete(source, "yaml")
	}
	return collectorResultOf(map[string]any{"sources": sources}), nil
}

func (h *Handler) handleGetCollectorSource(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	id, failure := managementID(args, "id")
	if failure != nil {
		return failure, nil
	}
	window, failure := collectorWindowArg(args)
	if failure != nil {
		return failure, nil
	}
	cluster, failure := optionalStringArg(args, "cluster")
	if failure != nil {
		return failure, nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	raw, err := upstream.GetCollectorSource(ctx, id)
	if err != nil {
		return collectorError(err), nil
	}
	source, failure := decodeCollectorData[map[string]any](raw)
	if failure != nil {
		return failure, nil
	}
	if kind := sourceKind(source); kind != "prometheus" {
		if cluster != "" {
			return validationErrorf("cluster", "remove it, because it only works for prometheus sources and this one is %s. For one cluster, use signoz_get_collector_telemetry", kind), nil
		}
		return sourceTelemetry(ctx, upstream, source, window), nil
	}
	raw, err = upstream.GetCollectorSourceStatus(ctx, id, window, cluster)
	if err != nil {
		return collectorError(err), nil
	}
	status, failure := decodeCollectorData[map[string]any](raw)
	if failure != nil {
		return failure, nil
	}
	return collectorResultOf(map[string]any{"source": source, "status": status}), nil
}

// sourceKind is empty on servers from before there were several kinds.
func sourceKind(source map[string]any) string {
	return cmp.Or(stringValue(source["kind"]), "prometheus")
}

func sourceTelemetry(ctx context.Context, upstream client.Client, source map[string]any, window string) *mcp.CallToolResult {
	raw, err := upstream.GetCollectorTelemetry(ctx, window, "", "")
	if err != nil {
		return collectorError(err)
	}
	telemetry, failure := decodeCollectorData[map[string]any](raw)
	if failure != nil {
		return failure
	}
	if message := stringValue(telemetry["error"]); message != "" {
		return upstreamResponseError("SigNoz could not read what the collectors report: " + message)
	}
	own := []any{}
	rows, _ := telemetry["sources"].([]any)
	for _, raw := range rows {
		if row, ok := raw.(map[string]any); ok && row["sourceId"] == source["id"] {
			own = append(own, row)
		}
	}
	var notes []string
	if len(own) == 0 {
		notes = append(notes, "Collectors reported nothing for this source in the time range. Check that it is enabled and applied with signoz_list_collector_clusters, and that collectors are connected with signoz_get_collector_cluster.")
	}
	return collectorResultOf(map[string]any{"source": source, "telemetry": own, "window": telemetry["window"]}, notes...)
}

func sourceBody(args, body map[string]any, kind string) ([]byte, *mcp.CallToolResult) {
	if failure := copyStringArgs(args, body, "name"); failure != nil {
		return nil, failure
	}
	if failure := copyIDListArg(args, body, "clusterIds"); failure != nil {
		return nil, failure
	}
	enabled, present, err := parseBoolArg(args, "enabled")
	if err != nil {
		return nil, validationResult(err.Error())
	}
	if present {
		body["enabled"] = enabled
	}
	var changes map[string]any
	if _, err := decodeJSONArg("spec", args["spec"], &changes); err != nil {
		return nil, validationError("spec", "use an object with the settings of the source")
	}
	spec, _ := body["spec"].(map[string]any)
	if spec == nil {
		spec = map[string]any{}
	}
	for _, name := range slices.Sorted(maps.Keys(changes)) {
		if known, ok := collectorSourceKinds[kind]; ok && !slices.Contains(known, name) {
			if len(known) == 0 {
				return nil, validationErrorf("spec", "remove %q, because %s has no settings", name, kind)
			}
			return nil, validationErrorf("spec", "remove %q, which %s does not use. Use only %s", name, kind, strings.Join(known, ", "))
		}
		if changes[name] == nil {
			delete(spec, name)
			continue
		}
		spec[name] = changes[name]
	}
	body["spec"] = spec
	return encodeCollectorBody(body)
}

func (h *Handler) handleCreateCollectorSource(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if failure := managementFields(args, "name", "kind", "enabled", "clusterIds", "spec"); failure != nil {
		return failure, nil
	}
	if _, failure := requireStringArg(args, "name"); failure != nil {
		return failure, nil
	}
	kind, _ := args["kind"].(string)
	if _, known := collectorSourceKinds[kind]; !known {
		return validationErrorf("kind", "choose %s", strings.Join(slices.Sorted(maps.Keys(collectorSourceKinds)), ", ")), nil
	}
	body, failure := sourceBody(args, map[string]any{"kind": kind, "clusterIds": []string{}}, kind)
	if failure != nil {
		return failure, nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	raw, err := upstream.CreateCollectorSource(ctx, body)
	return collectorResult("source", raw, err, collectorApplyNote), nil
}

func (h *Handler) handleUpdateCollectorSource(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if failure := managementFields(args, "id", "name", "enabled", "clusterIds", "spec"); failure != nil {
		return failure, nil
	}
	id, failure := managementID(args, "id")
	if failure != nil {
		return failure, nil
	}
	if len(pick(args, "name", "enabled", "clusterIds", "spec")) == 0 {
		return validationResult("Nothing to change. Set name, enabled, clusterIds or spec."), nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	raw, err := upstream.GetCollectorSource(ctx, id)
	if err != nil {
		return collectorError(err), nil
	}
	current, failure := decodeCollectorData[map[string]any](raw)
	if failure != nil {
		return failure, nil
	}
	body, failure := sourceBody(args, pick(current, "name", "enabled", "clusterIds", "spec"), sourceKind(current))
	if failure != nil {
		return failure, nil
	}
	raw, err = upstream.UpdateCollectorSource(ctx, id, body)
	return collectorResult("source", raw, err, collectorApplyNote), nil
}

func (h *Handler) handleDeleteCollectorSource(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return h.deleteCollectorRecord(ctx, req, func(c client.Client, id string) error { return c.DeleteCollectorSource(ctx, id) }, collectorApplyNote)
}
