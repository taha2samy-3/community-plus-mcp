package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/SigNoz/signoz-mcp-server/internal/client"
	mcp "github.com/SigNoz/signoz-mcp-server/internal/mcpcontract"
)

const (
	collectorClusterIDDescription = "Cluster UUID from signoz_list_collector_clusters."
	collectorApplyNote            = "Saved, but collectors do not run this yet. Call signoz_apply_collector_cluster for each affected cluster."
	collectorTokenNote            = "SigNoz shows this token only once. The collectors of the cluster need it to connect."
)

func (h *Handler) RegisterCollectorClusterHandlers(s *mcp.Server) {
	search := mcp.WithString("searchContext", mcp.Description(searchContextParamDescription))
	id := mcp.WithString("id", mcp.Required(), mcp.Description(collectorClusterIDDescription))
	endpoint := mcp.WithString("dataEndpoint", mcp.Description("OTLP URL that the collectors send telemetry to, such as https://signoz.example.com:4318."))
	labels := mcp.WithObject("labels", openObject(), mcp.Description(`Resource attributes added to all telemetry of the cluster, as string values. Example: {"env":"prod"}. On update this replaces all labels.`))

	h.addTool(s, mcp.NewTool("signoz_list_collector_clusters", "List collector clusters",
		withReadOnlyToolAnnotations(), search,
		mcp.WithDescription("List the OpenTelemetry Collector clusters that SigNoz manages, with connected collectors, the applied configuration version, its rollout and unappliedChanges. Start here for any signoz_*_collector_* tool. Needs SigNoz Community Plus."),
	), h.handleListCollectorClusters)
	h.addTool(s, mcp.NewTool("signoz_get_collector_cluster", "Get a collector cluster",
		withReadOnlyToolAnnotations(), search, id,
		mcp.WithString("version", intOrStringType(), mcp.Description("Also return the collector YAML of this configuration version. Omit for the history without YAML.")),
		mcp.WithDescription("Read one cluster with the machine, role, state and last error of each collector, plus its configuration history. rollout counts the collectors that run the newest version, failed or wait. Use it after signoz_apply_collector_cluster to see whether collectors run the new version: configState is pending, sent, applied or failed."),
	), h.handleGetCollectorCluster)
	h.addTool(s, mcp.NewTool("signoz_create_collector_cluster", "Create a collector cluster",
		withCreateToolAnnotations(), search, endpoint, labels,
		mcp.WithString("name", mcp.Required(), mcp.Description("Unique cluster name. Telemetry carries it as k8s.cluster.name.")),
		mcp.WithDescription("Add a cluster and return the token its collectors connect with. The token is a credential that SigNoz shows once, so pass it to the user and do not repeat it elsewhere. Add collectors with signoz_get_collector_install_command."),
	), h.handleCreateCollectorCluster)
	h.addTool(s, mcp.NewTool("signoz_update_collector_cluster", "Update a collector cluster",
		withUpdateToolAnnotations(), search, id, endpoint, labels,
		mcp.WithString("name", mcp.Description("New cluster name.")),
		mcp.WithDescription("Change the name, data endpoint or labels of a cluster. Omitted fields keep their value. Collectors get the change after signoz_apply_collector_cluster."),
	), h.handleUpdateCollectorCluster)
	h.addTool(s, mcp.NewTool("signoz_delete_collector_cluster", "Delete a collector cluster",
		withDeleteToolAnnotations(), search, id,
		mcp.WithDescription("Permanently delete a cluster and disconnect its collectors, which ends remote control of them. Confirm the cluster with the user first."),
	), h.handleDeleteCollectorCluster)
	h.addTool(s, mcp.NewTool("signoz_rotate_collector_cluster_token", "Rotate a collector cluster token",
		withDestructiveNonIdempotentToolAnnotations(), search, id,
		mcp.WithDescription("Replace the token of a cluster and return the new one once. The old token stops working and connected collectors are disconnected until they get the new one. Confirm with the user first."),
	), h.handleRotateCollectorClusterToken)
	h.addTool(s, mcp.NewTool("signoz_get_collector_changes", "Get unapplied collector changes",
		withReadOnlyToolAnnotations(), search, id,
		mcp.WithString("version", intOrStringType(), mcp.Description("Compare the newest version with this earlier one, to see what restoring it does. Omit for the saved settings that are not applied yet.")),
		mcp.WithDescription("List what collectors of a cluster get with the next signoz_apply_collector_cluster: added, removed, changed and moved sources and pipelines, with each pipeline before and after, and how many collectors take it per round. Show it to the user before you apply."),
	), h.handleGetCollectorChanges)
	h.addTool(s, mcp.NewTool("signoz_get_collector_telemetry", "Get collector telemetry",
		withReadOnlyToolAnnotations(), search, collectorWindowField(),
		mcp.WithString("clusterId", mcp.Description("Only this cluster. Omit for all.")),
		mcp.WithString("collector", mcp.Description("Only this collector: its instanceUid from signoz_get_collector_cluster. Adds CPU and memory over time.")),
		mcp.WithDescription("Read what collectors report about their own work: data received, refused, sent and failed for each signal, data of each source, data dropped by each pipeline step, and CPU, memory and disk queue of each collector. Use it to find lost data, overloaded collectors, or what a pipeline really drops. Needs SigNoz Community Plus."),
	), h.handleGetCollectorTelemetry)
	h.addTool(s, mcp.NewTool("signoz_apply_collector_cluster", "Apply collector settings to a cluster",
		withDestructiveNonIdempotentToolAnnotations(), search, id,
		mcp.WithString("version", intOrStringType(), mcp.Description("Restore this earlier version from signoz_get_collector_cluster instead of applying the saved settings.")),
		mcp.WithString("revision", mcp.Description("revision from signoz_get_collector_changes. Nothing is applied when somebody saved another change after that review. Not with version.")),
		mcp.WithDescription("Push the saved sources and pipelines to the collectors of one cluster as a new configuration version. Every saved change goes out together, including those of other users, and drop and sample steps discard telemetry for good. One collector gets it first, then five, then the rest, and a failure stops the others. Review it with signoz_get_collector_changes first and pass its revision, and check the outcome with signoz_get_collector_cluster."),
	), h.handleApplyCollectorCluster)
}

func collectorError(err error) *mcp.CallToolResult {
	var status *client.HTTPStatusError
	isPlain404 := errors.As(err, &status) && status.StatusCode == http.StatusNotFound && !json.Valid([]byte(status.Body))
	if isPlain404 || errors.Is(err, client.ErrNonJSONResponse) {
		return errorWithCode(CodeUnsupported, "This SigNoz server has no collector settings. They need SigNoz Community Plus. If the server has them, check the SigNoz API URL and any login proxy.")
	}
	return upstreamError(err)
}

func decodeCollectorData[T any](raw json.RawMessage) (T, *mcp.CallToolResult) {
	var envelope struct {
		Data *T `json:"data"`
	}
	var zero T
	if err := decodeJSONWithNumbers(raw, &envelope); err != nil || envelope.Data == nil {
		return zero, upstreamResponseError("SigNoz returned an unexpected response for its collector settings. If this was a write, read the record before repeating it.")
	}
	return *envelope.Data, nil
}

func collectorResult(key string, raw json.RawMessage, err error, notes ...string) *mcp.CallToolResult {
	if err != nil {
		return collectorError(err)
	}
	data, failure := decodeCollectorData[any](raw)
	if failure != nil {
		return failure
	}
	return collectorResultOf(map[string]any{key: data}, notes...)
}

func collectorResultOf(value map[string]any, notes ...string) *mcp.CallToolResult {
	res := managementResult(value)
	appendNotes(context.Background(), nil, res, notes...)
	return res
}

func (h *Handler) deleteCollectorRecord(ctx context.Context, req mcp.CallToolRequest, remove func(client.Client, string) error, notes ...string) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if failure := managementFields(args, "id"); failure != nil {
		return failure, nil
	}
	id, failure := managementID(args, "id")
	if failure != nil {
		return failure, nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	if err := remove(upstream, id); err != nil {
		return collectorError(err), nil
	}
	return collectorResultOf(map[string]any{"id": id, "deleted": true}, notes...), nil
}

// copyStringArgs sets the given text arguments in body and leaves the others alone.
func copyStringArgs(args, body map[string]any, names ...string) *mcp.CallToolResult {
	for _, name := range names {
		if raw, present := args[name]; present && raw != nil {
			value, ok := raw.(string)
			if !ok {
				return validationError(name, "must be a string")
			}
			body[name] = value
		}
	}
	return nil
}

func copyStringMapArg(args, body map[string]any, name string) *mcp.CallToolResult {
	var values map[string]string
	present, err := decodeJSONArg(name, args[name], &values)
	if err != nil {
		return validationError(name, "use an object with string values")
	}
	if present {
		body[name] = values
	}
	return nil
}

func copyIDListArg(args, body map[string]any, name string) *mcp.CallToolResult {
	if args[name] == nil {
		return nil
	}
	ids, err := parseStringList(name, args[name], "UUID", "id1", "id2")
	if err != nil {
		return validationResult(err.Error())
	}
	for _, id := range ids {
		if !client.ValidManagementID(id) {
			return validationErrorf(name, "%q is not a UUID", id)
		}
	}
	body[name] = ids
	return nil
}

func encodeCollectorBody(body map[string]any) ([]byte, *mcp.CallToolResult) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, InternalErrorResult("could not encode the request")
	}
	return encoded, nil
}

func pick(source map[string]any, names ...string) map[string]any {
	out := make(map[string]any, len(names))
	for _, name := range names {
		if value, ok := source[name]; ok {
			out[name] = value
		}
	}
	return out
}

func (h *Handler) handleListCollectorClusters(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	raw, err := upstream.ListCollectorClusters(ctx)
	return collectorResult("clusters", raw, err), nil
}

func collectorVersionArg(args map[string]any) (int, *mcp.CallToolResult) {
	version, present, err := parseOptionalIntArg(args, "version")
	if err != nil || present && version < 1 {
		return 0, validationError("version", "use a version number from signoz_get_collector_cluster, starting at 1")
	}
	return version, nil
}

func (h *Handler) handleGetCollectorCluster(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	id, failure := managementID(args, "id")
	if failure != nil {
		return failure, nil
	}
	version, failure := collectorVersionArg(args)
	if failure != nil {
		return failure, nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	raw, err := upstream.GetCollectorCluster(ctx, id)
	if err != nil {
		return collectorError(err), nil
	}
	cluster, failure := decodeCollectorData[map[string]any](raw)
	if failure != nil {
		return failure, nil
	}
	raw, err = upstream.ListCollectorClusterVersions(ctx, id)
	if err != nil {
		return collectorError(err), nil
	}
	versions, failure := decodeCollectorData[[]map[string]any](raw)
	if failure != nil {
		return failure, nil
	}
	found := version == 0
	var notes []string
	for _, item := range versions {
		if fmt.Sprint(item["version"]) == fmt.Sprint(version) {
			found = true
			if item["yaml"] == nil {
				notes = append(notes, "SigNoz leaves the YAML out for viewers. An editor or admin key can read it.")
			}
			continue
		}
		delete(item, "yaml")
	}
	if !found {
		return errorWithCode(CodeNotFound, fmt.Sprintf("This cluster has no configuration version %d. Call signoz_get_collector_cluster without version for the history.", version)), nil
	}
	return collectorResultOf(map[string]any{"cluster": cluster, "versions": versions}, notes...), nil
}

func (h *Handler) handleCreateCollectorCluster(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if failure := managementFields(args, "name", "dataEndpoint", "labels"); failure != nil {
		return failure, nil
	}
	if _, failure := requireStringArg(args, "name"); failure != nil {
		return failure, nil
	}
	body, failure := clusterBody(args, map[string]any{})
	if failure != nil {
		return failure, nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	raw, err := upstream.CreateCollectorCluster(ctx, body)
	return collectorResult("cluster", raw, err, collectorTokenNote), nil
}

func clusterBody(args, body map[string]any) ([]byte, *mcp.CallToolResult) {
	if failure := copyStringArgs(args, body, "name", "dataEndpoint"); failure != nil {
		return nil, failure
	}
	if failure := copyStringMapArg(args, body, "labels"); failure != nil {
		return nil, failure
	}
	return encodeCollectorBody(body)
}

func (h *Handler) handleUpdateCollectorCluster(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if failure := managementFields(args, "id", "name", "dataEndpoint", "labels"); failure != nil {
		return failure, nil
	}
	id, failure := managementID(args, "id")
	if failure != nil {
		return failure, nil
	}
	if len(pick(args, "name", "dataEndpoint", "labels")) == 0 {
		return validationResult("Nothing to change. Set name, dataEndpoint or labels."), nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	raw, err := upstream.GetCollectorCluster(ctx, id)
	if err != nil {
		return collectorError(err), nil
	}
	current, failure := decodeCollectorData[map[string]any](raw)
	if failure != nil {
		return failure, nil
	}
	body, failure := clusterBody(args, pick(current, "name", "dataEndpoint", "labels"))
	if failure != nil {
		return failure, nil
	}
	raw, err = upstream.UpdateCollectorCluster(ctx, id, body)
	return collectorResult("cluster", raw, err, collectorApplyNote), nil
}

func (h *Handler) handleDeleteCollectorCluster(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return h.deleteCollectorRecord(ctx, req, func(c client.Client, id string) error { return c.DeleteCollectorCluster(ctx, id) })
}

func (h *Handler) handleRotateCollectorClusterToken(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if failure := managementFields(args, "id"); failure != nil {
		return failure, nil
	}
	id, failure := managementID(args, "id")
	if failure != nil {
		return failure, nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	raw, err := upstream.RotateCollectorClusterToken(ctx, id)
	return collectorResult("cluster", raw, err, collectorTokenNote), nil
}

func (h *Handler) handleGetCollectorChanges(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	id, failure := managementID(args, "id")
	if failure != nil {
		return failure, nil
	}
	version, failure := collectorVersionArg(args)
	if failure != nil {
		return failure, nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	raw, err := upstream.GetCollectorClusterChanges(ctx, id, version)
	if err != nil {
		return collectorError(err), nil
	}
	changes, failure := decodeCollectorData[map[string]any](raw)
	if failure != nil {
		return failure, nil
	}
	delete(changes, "fromYaml")
	delete(changes, "toYaml")
	return collectorResultOf(changes), nil
}

func (h *Handler) handleGetCollectorTelemetry(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	window, failure := collectorWindowArg(args)
	if failure != nil {
		return failure, nil
	}
	cluster := ""
	if args["clusterId"] != nil {
		if cluster, failure = managementID(args, "clusterId"); failure != nil {
			return failure, nil
		}
	}
	collector, failure := optionalStringArg(args, "collector")
	if failure != nil {
		return failure, nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	raw, err := upstream.GetCollectorTelemetry(ctx, window, cluster, collector)
	if err != nil {
		return collectorError(err), nil
	}
	telemetry, failure := decodeCollectorData[map[string]any](raw)
	if failure != nil {
		return failure, nil
	}
	if message := stringValue(telemetry["error"]); message != "" {
		return upstreamResponseError("SigNoz could not read what the collectors report: " + message), nil
	}
	return collectorResultOf(telemetry), nil
}

func (h *Handler) handleApplyCollectorCluster(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if failure := managementFields(args, "id", "version", "revision"); failure != nil {
		return failure, nil
	}
	id, failure := managementID(args, "id")
	if failure != nil {
		return failure, nil
	}
	version, failure := collectorVersionArg(args)
	if failure != nil {
		return failure, nil
	}
	revision, failure := optionalStringArg(args, "revision")
	if failure != nil {
		return failure, nil
	}
	if revision != "" && version > 0 {
		return validationError("revision", "pass it only without version"), nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	var raw json.RawMessage
	if revision != "" {
		raw, err = upstream.ApplyReviewedCollectorCluster(ctx, id, revision)
	} else {
		raw, err = upstream.ApplyCollectorCluster(ctx, id, fmt.Appendf(nil, `{"version":%d}`, version))
	}
	if err != nil {
		return collectorError(err), nil
	}
	applied, failure := decodeCollectorData[map[string]any](raw)
	if failure != nil {
		return failure, nil
	}
	delete(applied, "yaml")
	return collectorResultOf(map[string]any{"version": applied}, "Collectors report the outcome later. Check configState with signoz_get_collector_cluster."), nil
}
