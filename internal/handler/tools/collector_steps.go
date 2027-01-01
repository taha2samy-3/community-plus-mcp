package tools

import (
	"maps"
	"slices"
	"strings"

	mcp "github.com/SigNoz/signoz-mcp-server/internal/mcpcontract"
)

type collectorStep struct {
	kind    string
	signals []string
	// fields are those that SigNoz reads for the type. It ignores the others.
	fields []string
	// rows are the keys of each object in fields.
	rows []string
}

var (
	collectorSignals = []string{"logs", "metrics", "traces"}
	logsOnly         = []string{"logs"}
	logsAndTraces    = []string{"logs", "traces"}

	collectorSteps = []collectorStep{
		{"parse", logsOnly, []string{"where", "format", "from", "pattern", "prefix", "keepExisting"}, nil},
		{"severity", logsOnly, []string{"where", "from", "values", "else"}, nil},
		{"time", logsOnly, []string{"where", "from", "format", "timezone"}, nil},
		{"trace", logsOnly, []string{"where", "traceIdFrom", "spanIdFrom", "traceFlagsFrom"}, nil},
		{"set", collectorSignals, []string{"where", "fields"}, []string{"to", "value", "valueType", "from", "ifExists"}},
		{"map", collectorSignals, []string{"where", "from", "to", "values", "else", "removeFrom"}, nil},
		{"rename", collectorSignals, []string{"where", "fields"}, []string{"from", "to"}},
		{"remove", collectorSignals, []string{"where", "fields", "pattern", "onlyListed", "includeResource", "combine"}, []string{"from"}},
		{"mask", logsAndTraces, []string{"where", "data", "patterns", "skipFields", "maskWith"}, nil},
		{"drop", collectorSignals, []string{"where"}, nil},
		{"keep", collectorSignals, []string{"where"}, nil},
		{"sample", logsAndTraces, []string{"rules", "percent", "maxSpansPerSecond", "countRequests"}, nil},
		{"rename_metric", []string{"metrics"}, []string{"where", "fields"}, []string{"from", "to"}},
	}
	traceOnlyStepFields  = []string{"maxSpansPerSecond", "countRequests"}
	metricOnlyStepFields = []string{"combine"}
)

func stepProperty(kind, description string, values ...string) map[string]any {
	property := map[string]any{"type": kind, "description": description}
	if len(values) > 0 {
		property["enum"] = values
	}
	return property
}

func stepList(description string, item map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": item, "description": description}
}

func stepRow(required []string, properties map[string]any) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": required, "properties": properties}
}

func collectorStepsField(description string, opts ...mcp.PropertyOption) mcp.ToolOption {
	kinds := make([]string, len(collectorSteps))
	for i, step := range collectorSteps {
		kinds[i] = step.kind
	}
	item := stepRow([]string{"type"}, map[string]any{
		"type": stepProperty("string", "parse, severity, time, trace: logs only. mask, sample: logs and traces. rename_metric: metrics only. "+
			"The others work on all signals. drop removes what where matches, and keep removes the rest. rename changes attributes or metric labels.", kinds...),
		"note":     stepProperty("string", "Comment that people see beside the step."),
		"disabled": stepProperty("boolean", "true keeps the step in the pipeline without running it."),
		"where":    stepProperty("string", "Condition in the filter language, such as http.status_code >= 500. Limits the step. Required by keep, and by drop without a pipeline filter. Not for sample."),

		"from":         stepProperty("string", "Field that parse, severity, time or map reads. parse reads the log body without it."),
		"format":       stepProperty("string", "parse: json, regex, grok or key_value. time: auto (ISO 8601 or Unix), iso8601, unix, unix_ms, unix_us, unix_ns, or a strptime layout such as %Y-%m-%d %H:%M:%S,%f."),
		"pattern":      stepProperty("string", "parse regex: regex with named groups, such as (?P<status>[0-9]+). parse grok: pattern such as %{WORD:verb} %{INT:status:int}. remove: regex of more attribute names."),
		"timezone":     stepProperty("string", "time: time zone of times that do not name one, such as Africa/Cairo. Defaults to UTC."),
		"prefix":       stepProperty("string", "parse: text before the names of the new attributes."),
		"keepExisting": stepProperty("boolean", "parse: leave attributes that already have a value."),

		"traceIdFrom":    stepProperty("string", "trace: field with the trace ID, 32 hex digits. A trace step needs at least one of traceIdFrom, spanIdFrom and traceFlagsFrom."),
		"spanIdFrom":     stepProperty("string", "trace: field with the span ID, 16 hex digits."),
		"traceFlagsFrom": stepProperty("string", "trace: field with the trace flags, 2 hex digits."),

		"fields": stepList("set: writes value, or the value of from, to to. rename and rename_metric: from becomes to. remove: deletes from.", stepRow([]string{}, map[string]any{
			"from":      stepProperty("string", "Field to read, rename or delete, or the old metric name."),
			"to":        stepProperty("string", "Field to write, or the new name."),
			"value":     stepProperty("string", "set: fixed value as text."),
			"valueType": stepProperty("string", "set: type of value. Defaults to string.", "string", "number", "bool"),
			"ifExists":  stepProperty("string", "set: when to already has a value, replace it (default) or keep it. only: write only when it has one.", "replace", "keep", "only"),
		})),
		"to": stepProperty("string", "map: field that gets the result. It can be the same as from."),
		"values": stepList("map, severity: values of from and what each becomes. severity uses TRACE, DEBUG, INFO, WARN, ERROR or FATAL.", stepRow([]string{"from", "to"}, map[string]any{
			"from": stepList("Values to match.", stepProperty("string", "Exact value as text.")),
			"to":   stepProperty("string", "Result for these values."),
		})),
		"else":       stepProperty("string", "map, severity: result for values that are not listed. Omit to leave them alone."),
		"removeFrom": stepProperty("boolean", "map: delete from afterwards."),

		"onlyListed":      stepProperty("boolean", "remove: keep only fields and pattern, and delete all other attributes."),
		"includeResource": stepProperty("boolean", "remove: also delete resource fields. The filter and where must then use only resource fields."),
		"combine":         stepProperty("string", "remove on metrics: how series that become equal are joined. Without it they collide and charts can be wrong.", "sum", "mean", "max", "min"),

		"data":       stepList("mask: known data to hide.", stepProperty("string", "Kind of data.", "email", "card", "secret", "phone", "iban", "ipv4", "ipv6")),
		"patterns":   stepList("mask: regexes of more text to hide.", stepProperty("string", "Regex that does not match empty text.")),
		"skipFields": stepList("mask: attributes to leave alone.", stepProperty("string", "Attribute name.")),
		"maskWith":   stepProperty("string", "mask: text writes ****, and hash keeps equal values equal. Defaults to text.", "text", "hash"),

		"rules": stepList("sample: the first rule that matches decides. On traces, a rule can use trace_duration_ms.", stepRow([]string{"where", "percent"}, map[string]any{
			"where":   stepProperty("string", "Condition in the filter language."),
			"percent": stepProperty("number", "Percent to keep, 0 to 100."),
		})),
		"percent":           stepProperty("number", "sample: percent to keep of everything that no rule matches, 0 to 100. Defaults to 100."),
		"maxSpansPerSecond": stepProperty("integer", "sample on traces: limit for each rule in each collector."),
		"countRequests":     stepProperty("boolean", "sample on traces: store request counts and durations as metrics before sampling."),
	})
	return mcp.WithArray("steps", append(opts, mcp.Items(item), mcp.Description(description))...)
}

func (s collectorStep) allowed(signal string) []string {
	return slices.DeleteFunc(append([]string{"type", "note", "disabled"}, s.fields...), func(name string) bool {
		return signal != "traces" && slices.Contains(traceOnlyStepFields, name) ||
			signal != "metrics" && slices.Contains(metricOnlyStepFields, name)
	})
}

// SigNoz ignores fields that a step does not use, so a misspelled condition would widen a drop.
func collectorStepsArg(args map[string]any, signal string) ([]map[string]any, *mcp.CallToolResult) {
	var steps []map[string]any
	present, err := decodeJSONArg("steps", args["steps"], &steps)
	if err != nil {
		return nil, validationError("steps", "use an array of step objects")
	}
	if !present {
		return nil, nil
	}
	var kinds []string
	for _, step := range collectorSteps {
		if slices.Contains(step.signals, signal) {
			kinds = append(kinds, step.kind)
		}
	}
	for i, step := range steps {
		kind, _ := step["type"].(string)
		if !slices.Contains(kinds, kind) {
			return nil, validationErrorf("steps", "step %d: type %q is not for %s. Use one of %s", i+1, kind, signal, strings.Join(kinds, ", "))
		}
		definition := collectorSteps[slices.IndexFunc(collectorSteps, func(s collectorStep) bool { return s.kind == kind })]
		if failure := onlyStepKeys(i, kind, step, definition.allowed(signal)); failure != nil {
			return nil, failure
		}
		for list, keys := range map[string][]string{"fields": definition.rows, "values": {"from", "to"}, "rules": {"where", "percent"}} {
			rows, _ := step[list].([]any)
			for _, raw := range rows {
				row, ok := raw.(map[string]any)
				if !ok {
					return nil, validationErrorf("steps", "step %d: %s needs objects with %s", i+1, list, strings.Join(keys, ", "))
				}
				if failure := onlyStepKeys(i, list, row, keys); failure != nil {
					return nil, failure
				}
				if list == "rules" && row["percent"] == nil {
					return nil, validationErrorf("steps", "step %d: every sample rule needs a percent", i+1)
				}
			}
		}
	}
	if steps == nil {
		steps = []map[string]any{}
	}
	return steps, nil
}

func onlyStepKeys(index int, what string, object map[string]any, allowed []string) *mcp.CallToolResult {
	for _, name := range slices.Sorted(maps.Keys(object)) {
		if !slices.Contains(allowed, name) {
			return validationErrorf("steps", "step %d: remove %q, which %s does not use. Use only %s", index+1, name, what, strings.Join(allowed, ", "))
		}
	}
	return nil
}
