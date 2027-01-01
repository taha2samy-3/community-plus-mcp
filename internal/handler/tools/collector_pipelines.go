package tools

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/SigNoz/signoz-mcp-server/internal/client"
	mcp "github.com/SigNoz/signoz-mcp-server/internal/mcpcontract"
)

const (
	collectorPipelineIDDescription = "Pipeline UUID from signoz_list_collector_pipelines."
	defaultCollectorPreviewLimit   = 10
	maxCollectorPreviewLimit       = 50
)

func (h *Handler) RegisterCollectorPipelineHandlers(s *mcp.Server) {
	search := mcp.WithString("searchContext", mcp.Description(searchContextParamDescription))
	id := mcp.WithString("id", mcp.Required(), mcp.Description(collectorPipelineIDDescription))
	signal := func(description string, opts ...mcp.PropertyOption) mcp.ToolOption {
		return mcp.WithString("signal", append(opts, mcp.Enum(collectorSignals...), mcp.Description(description))...)
	}
	enabled := mcp.WithString("enabled", boolOrStringType(), mcp.Description("Whether collectors run the pipeline after the next apply. New pipelines are enabled by default."))
	allClusters := mcp.WithString("allClusters", boolOrStringType(), mcp.Description("true runs the pipeline in every cluster, including future ones. Use either this or clusterIds."))
	clusterIDs := mcp.WithArray("clusterIds", mcp.WithStringItems(), mcp.Description("UUIDs of the clusters that run the pipeline, from signoz_list_collector_clusters. Replaces the whole list."))
	about := mcp.WithString("description", mcp.Description("Why the pipeline exists."))
	filter := mcp.WithString("filter", mcp.Description("Data the pipeline works on, in the filter language of the Explorer, such as service.name = 'web' AND severity_text IN ['DEBUG', 'INFO']. Other data passes unchanged. Empty selects everything."))

	h.addTool(s, mcp.NewTool("signoz_list_collector_pipelines", "List collector pipelines",
		withReadOnlyToolAnnotations(), search, signal("Whose pipelines to list.", mcp.Required()),
		mcp.WithDescription("List the pipelines that managed collectors run on one signal before it reaches SigNoz, in run order, with their filter, steps and state in each cluster. For pipelines that SigNoz runs itself after logs arrive, use signoz_list_log_pipelines. Needs SigNoz Community Plus."),
	), h.handleListCollectorPipelines)
	h.addTool(s, mcp.NewTool("signoz_preview_collector_pipeline", "Preview a collector pipeline",
		withReadOnlyToolAnnotations(), search, signal("Signal the steps work on.", mcp.Required()),
		mcp.WithString("id", mcp.Description("Saved pipeline to test. Omit to test new steps after the saved pipelines.")),
		filter, collectorStepsField("Draft steps in run order. Omit to test the saved steps of id."),
		collectorWindowField(),
		mcp.WithString("limit", intOrStringType(), mcp.DefaultString(fmt.Sprint(defaultCollectorPreviewLimit)), mcp.Description("Samples to return, 1 to 50. Defaults to 10.")),
		mcp.WithString("sampleFilter", mcp.Description("Extra filter that only chooses the samples, such as http.route = '/health'. It is not saved with the pipeline.")),
		mcp.WithArray("clusterIds", mcp.WithStringItems(), mcp.Description("Only read data of these clusters. Defaults to the clusters of a saved pipeline, or all.")),
		mcp.WithDescription("Run a pipeline on stored telemetry without saving. Returns how much data arrives and stays after each step, and samples before and after with the step that changed or dropped them. Counts are measured on the samples and scaled when estimatedFrom is set. Saved pipelines of the signal run too, in their order. Use it before signoz_create_collector_pipeline or signoz_update_collector_pipeline."),
	), h.handlePreviewCollectorPipeline)
	h.addTool(s, mcp.NewTool("signoz_create_collector_pipeline", "Create a collector pipeline",
		withCreateToolAnnotations(), search, signal("Signal the steps work on.", mcp.Required()),
		mcp.WithString("name", mcp.Required(), mcp.Description("Unique pipeline name.")), about, enabled, allClusters, clusterIDs,
		filter, collectorStepsField(`Steps in run order. Example for logs: [{"type":"parse","format":"json"},{"type":"drop","where":"http.route = '/health'"},{"type":"mask","data":["email"]}].`, mcp.Required()),
		mcp.WithDescription("Save a filter and steps that parse, change, mask, drop or sample logs, metrics or traces in the collectors, after all other pipelines of the signal. Set allClusters or clusterIds. Dropped telemetry never reaches SigNoz, so test the steps with signoz_preview_collector_pipeline first. Collectors run them after signoz_apply_collector_cluster."),
	), h.handleCreateCollectorPipeline)
	h.addTool(s, mcp.NewTool("signoz_update_collector_pipeline", "Update a collector pipeline",
		withUpdateToolAnnotations(), search, id, signal("Signal of the pipeline. Required unless only enabled changes."),
		mcp.WithString("name", mcp.Description("New pipeline name.")), about, enabled, allClusters, clusterIDs,
		filter, collectorStepsField("All steps in run order. They replace the saved steps, so start from signoz_list_collector_pipelines."),
		mcp.WithDescription("Change a collector pipeline, or turn it on or off with enabled alone. Omitted fields keep their value. Test new steps with signoz_preview_collector_pipeline first. Collectors get the change after signoz_apply_collector_cluster."),
	), h.handleUpdateCollectorPipeline)
	h.addTool(s, mcp.NewTool("signoz_delete_collector_pipeline", "Delete a collector pipeline",
		withDeleteToolAnnotations(), search, id,
		mcp.WithDescription("Permanently delete a collector pipeline. Collectors stop running it after signoz_apply_collector_cluster, and data it dropped arrives again. To pause it, set enabled to false with signoz_update_collector_pipeline."),
	), h.handleDeleteCollectorPipeline)
	h.addTool(s, mcp.NewTool("signoz_reorder_collector_pipelines", "Reorder collector pipelines",
		withUpdateToolAnnotations(), search, signal("Whose pipelines to reorder.", mcp.Required()),
		mcp.WithArray("ids", mcp.Required(), mcp.WithStringItems(), mcp.Description("UUIDs of every pipeline of the signal, first to run first.")),
		mcp.WithDescription("Set the order in which the collector pipelines of a signal run. Each pipeline gets the output of the one before, so the order can change results. Collectors get the change after signoz_apply_collector_cluster."),
	), h.handleReorderCollectorPipelines)
}

func collectorSignalArg(args map[string]any) (string, *mcp.CallToolResult) {
	signal, _ := args["signal"].(string)
	if !slices.Contains(collectorSignals, signal) {
		return "", validationError("signal", "choose logs, metrics or traces")
	}
	return signal, nil
}

func listCollectorPipelines(ctx context.Context, upstream client.Client, signal string) ([]map[string]any, *mcp.CallToolResult) {
	raw, err := upstream.ListCollectorPipelines(ctx, signal)
	if err != nil {
		return nil, collectorError(err)
	}
	return decodeCollectorData[[]map[string]any](raw)
}

func findCollectorPipeline(ctx context.Context, upstream client.Client, signal, id string) (map[string]any, *mcp.CallToolResult) {
	pipelines, failure := listCollectorPipelines(ctx, upstream, signal)
	if failure != nil {
		return nil, failure
	}
	for _, pipeline := range pipelines {
		if pipeline["id"] == id {
			return pipeline, nil
		}
	}
	return nil, errorWithCode(CodeNotFound, fmt.Sprintf("No %s pipeline has this id. Check signal and the ids in signoz_list_collector_pipelines.", signal))
}

func (h *Handler) handleListCollectorPipelines(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	signal, failure := collectorSignalArg(req.GetArguments())
	if failure != nil {
		return failure, nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	pipelines, failure := listCollectorPipelines(ctx, upstream, signal)
	if failure != nil {
		return failure, nil
	}
	return collectorResultOf(map[string]any{"pipelines": pipelines}), nil
}

func (h *Handler) handlePreviewCollectorPipeline(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if failure := managementFields(args, "signal", "id", "filter", "steps", "timeRange", "limit", "sampleFilter", "clusterIds"); failure != nil {
		return failure, nil
	}
	signal, failure := collectorSignalArg(args)
	if failure != nil {
		return failure, nil
	}
	steps, failure := collectorStepsArg(args, signal)
	if failure != nil {
		return failure, nil
	}
	id := ""
	if args["id"] != nil {
		if id, failure = managementID(args, "id"); failure != nil {
			return failure, nil
		}
	}
	if steps == nil && id == "" {
		return validationError("steps", "set steps to test new ones, or id to test a saved pipeline"), nil
	}
	window, failure := collectorWindowArg(args)
	if failure != nil {
		return failure, nil
	}
	limit, present, err := parseOptionalIntArg(args, "limit")
	if err != nil || present && (limit < 1 || limit > maxCollectorPreviewLimit) {
		return validationErrorf("limit", "use 1 to %d", maxCollectorPreviewLimit), nil
	}
	if !present {
		limit = defaultCollectorPreviewLimit
	}
	body := map[string]any{"window": window, "limit": limit}
	sampleFilter, failure := optionalStringArg(args, "sampleFilter")
	if failure != nil {
		return failure, nil
	}
	if sampleFilter != "" {
		body["search"] = sampleFilter
	}
	if failure := copyIDListArg(args, body, "clusterIds"); failure != nil {
		return failure, nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	body["pipeline"] = map[string]any{"name": "New pipeline"}
	if id != "" {
		saved, failure := findCollectorPipeline(ctx, upstream, signal, id)
		if failure != nil {
			return failure, nil
		}
		body["pipeline"] = pick(saved, "id", "name")
		if all, _ := saved["allClusters"].(bool); !all && body["clusterIds"] == nil {
			body["clusterIds"] = saved["clusterIds"]
		}
		maps.Copy(body, pick(saved, "filter", "steps"))
	}
	if failure := copyStringArgs(args, body, "filter"); failure != nil {
		return failure, nil
	}
	if steps != nil {
		body["steps"] = steps
	}
	encoded, failure := encodeCollectorBody(body)
	if failure != nil {
		return failure, nil
	}
	raw, err := upstream.PreviewCollectorPipeline(ctx, signal, encoded)
	if err != nil {
		return collectorError(err), nil
	}
	preview, failure := decodeCollectorData[map[string]any](raw)
	if failure != nil {
		return failure, nil
	}
	if message := stringValue(preview["error"]); message != "" {
		return upstreamResponseError("SigNoz could not run the preview: " + message), nil
	}
	delete(preview, "generatedYaml")
	return collectorResultOf(preview), nil
}

func pipelineBody(args, body map[string]any, signal string) ([]byte, *mcp.CallToolResult) {
	if failure := copyStringArgs(args, body, "name", "description", "filter"); failure != nil {
		return nil, failure
	}
	for _, name := range []string{"enabled", "allClusters"} {
		value, present, err := parseBoolArg(args, name)
		if err != nil {
			return nil, validationResult(err.Error())
		}
		if present {
			body[name] = value
		}
	}
	if args["clusterIds"] != nil {
		if all, _, _ := parseBoolArg(args, "allClusters"); all {
			return nil, validationError("clusterIds", "remove it or set allClusters to false")
		}
		if failure := copyIDListArg(args, body, "clusterIds"); failure != nil {
			return nil, failure
		}
		body["allClusters"] = false
	}
	if all, _ := body["allClusters"].(bool); all {
		body["clusterIds"] = []string{}
	}
	steps, failure := collectorStepsArg(args, signal)
	if failure != nil {
		return nil, failure
	}
	if steps != nil {
		body["steps"] = steps
	}
	return encodeCollectorBody(body)
}

func (h *Handler) handleCreateCollectorPipeline(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if failure := managementFields(args, "signal", "name", "description", "enabled", "allClusters", "clusterIds", "filter", "steps"); failure != nil {
		return failure, nil
	}
	signal, failure := collectorSignalArg(args)
	if failure != nil {
		return failure, nil
	}
	if _, failure := requireStringArg(args, "name"); failure != nil {
		return failure, nil
	}
	if args["steps"] == nil {
		return validationError("steps", "set at least one step"), nil
	}
	allClusters, _, err := parseBoolArg(args, "allClusters")
	if err != nil {
		return validationResult(err.Error()), nil
	}
	chosen := map[string]any{}
	if failure := copyIDListArg(args, chosen, "clusterIds"); failure != nil {
		return failure, nil
	}
	if ids, _ := chosen["clusterIds"].([]string); !allClusters && len(ids) == 0 {
		return validationError("clusterIds", "choose clusters, or set allClusters to true"), nil
	}
	body, failure := pipelineBody(args, map[string]any{"signal": signal, "enabled": true}, signal)
	if failure != nil {
		return failure, nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	raw, err := upstream.CreateCollectorPipeline(ctx, body)
	return collectorResult("pipeline", raw, err, collectorApplyNote), nil
}

func (h *Handler) handleUpdateCollectorPipeline(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if failure := managementFields(args, "id", "signal", "name", "description", "enabled", "allClusters", "clusterIds", "filter", "steps"); failure != nil {
		return failure, nil
	}
	id, failure := managementID(args, "id")
	if failure != nil {
		return failure, nil
	}
	enabled, switched, err := parseBoolArg(args, "enabled")
	if err != nil {
		return validationResult(err.Error()), nil
	}
	isSwitchOnly := len(pick(args, "name", "description", "allClusters", "clusterIds", "filter", "steps")) == 0
	if isSwitchOnly && !switched {
		return validationResult("Nothing to change. Set name, description, enabled, allClusters, clusterIds, filter or steps."), nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	if isSwitchOnly {
		raw, err := upstream.SwitchCollectorPipeline(ctx, id, enabled)
		return collectorResult("pipeline", raw, err, collectorApplyNote), nil
	}
	signal, failure := collectorSignalArg(args)
	if failure != nil {
		return failure, nil
	}
	current, failure := findCollectorPipeline(ctx, upstream, signal, id)
	if failure != nil {
		return failure, nil
	}
	body, failure := pipelineBody(args, pick(current, "name", "description", "enabled", "allClusters", "clusterIds", "filter", "steps"), signal)
	if failure != nil {
		return failure, nil
	}
	raw, err := upstream.UpdateCollectorPipeline(ctx, id, body)
	return collectorResult("pipeline", raw, err, collectorApplyNote), nil
}

func (h *Handler) handleDeleteCollectorPipeline(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return h.deleteCollectorRecord(ctx, req, func(c client.Client, id string) error { return c.DeleteCollectorPipeline(ctx, id) }, collectorApplyNote)
}

func (h *Handler) handleReorderCollectorPipelines(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	if failure := managementFields(args, "signal", "ids"); failure != nil {
		return failure, nil
	}
	signal, failure := collectorSignalArg(args)
	if failure != nil {
		return failure, nil
	}
	body := map[string]any{"signal": signal}
	if failure := copyIDListArg(args, body, "ids"); failure != nil {
		return failure, nil
	}
	if ids, _ := body["ids"].([]string); len(ids) == 0 {
		return validationError("ids", "list every pipeline of the signal"), nil
	}
	encoded, failure := encodeCollectorBody(body)
	if failure != nil {
		return failure, nil
	}
	upstream, err := h.GetClient(ctx)
	if err != nil {
		return clientError(err), nil
	}
	if err := upstream.ReorderCollectorPipelines(ctx, encoded); err != nil {
		return collectorError(err), nil
	}
	return collectorResultOf(body, collectorApplyNote), nil
}
